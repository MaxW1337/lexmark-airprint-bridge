package queue

import (
	"context"
	"io"
	"log/slog"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/backend"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/metrics"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/store"
)

type fakeDeliverer struct {
	calls atomic.Int32
	done  chan int
}

func (f *fakeDeliverer) Send(_ context.Context, _ config.PrinterConfig, _ string, _ string, _ jobs.Options, data []byte) (backend.Result, error) {
	f.calls.Add(1)
	if f.done != nil {
		f.done <- len(data)
	}
	return backend.Result{BackendUsed: "ipp", BytesSent: int64(len(data))}, nil
}

func TestQueueEnqueueAndRecover(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.WorkerConcurrency = 2
	cfg.Printers = []config.PrinterConfig{
		{ID: "cx517de", Name: "Lexmark CX517de", Host: "192.168.1.50", Enabled: true},
	}

	st, err := store.Open(cfg)
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := &metrics.Registry{}
	del := &fakeDeliverer{done: make(chan int, 2)}

	// Enqueue before starting workers (simulates jobs persisted before a restart).
	q, err := New(log, st, reg, del)
	if err != nil {
		t.Fatalf("queue.New failed: %v", err)
	}
	j := st.AddJob(jobs.Job{
		PrinterID: "cx517de",
		Name:      "Recovered Photo",
		Options:   jobs.Options{ColorMode: "monochrome", PrintQuality: 5},
	})
	payload := []byte("%PDF-1.4\npersisted")
	if err := q.Enqueue(j.ID, payload); err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}
	if _, err := os.Stat(q.SpoolPath(j.ID)); err != nil {
		t.Fatalf("expected spool file to exist: %v", err)
	}

	// Start a fresh queue instance to verify crash recovery from disk.
	q2, err := New(log, st, reg, del)
	if err != nil {
		t.Fatalf("queue.New(2) failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q2.Start(ctx)

	select {
	case got := <-del.done:
		if got != len(payload) {
			t.Fatalf("delivered %d bytes, want %d", got, len(payload))
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for recovered job delivery")
	}

	cancel()
	q2.Wait()

	rec, ok := st.GetJob(j.ID)
	if !ok || rec.Status != jobs.StatusCompleted {
		t.Fatalf("unexpected job state after recovery: %+v (ok=%v)", rec, ok)
	}
	if _, err := os.Stat(q.SpoolPath(j.ID)); !os.IsNotExist(err) {
		t.Fatalf("expected spool file to be cleaned up after completion")
	}
}
