package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/backend"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/metrics"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/store"
)

// Deliverer sends prepared PDF bytes to a target printer.
type Deliverer interface {
	Send(ctx context.Context, p config.PrinterConfig, jobName, user string, opts jobs.Options, pdfData []byte) (backend.Result, error)
}

// Queue provides a persistent, crash-recoverable print queue backed by /data/spool
// with a configurable worker pool and per-printer serialization so jobs to the same
// physical printer never interleave while different printers process in parallel.
type Queue struct {
	log       *slog.Logger
	store     *store.Store
	metrics   *metrics.Registry
	deliverer Deliverer
	spoolDir  string

	mu            sync.Mutex
	cond          *sync.Cond
	pending       []int
	queuedSet     map[int]struct{}
	printerLocked map[string]bool
	stopped       bool
	wg            sync.WaitGroup
}

// New creates a persistent print queue storing spooled PDFs under <dataDir>/spool.
func New(log *slog.Logger, st *store.Store, m *metrics.Registry, d Deliverer) (*Queue, error) {
	cfg := st.GetConfig()
	spoolDir := filepath.Join(cfg.DataDir, "spool")
	if err := os.MkdirAll(spoolDir, 0o750); err != nil {
		return nil, fmt.Errorf("create spool dir %q: %w", spoolDir, err)
	}
	q := &Queue{
		log:           log.With("component", "queue"),
		store:         st,
		metrics:       m,
		deliverer:     d,
		spoolDir:      spoolDir,
		queuedSet:     make(map[int]struct{}),
		printerLocked: make(map[string]bool),
	}
	q.cond = sync.NewCond(&q.mu)
	return q, nil
}

// Start recovers any queued/processing jobs from disk and launches worker goroutines.
func (q *Queue) Start(ctx context.Context) {
	cfg := q.store.GetConfig()
	workers := cfg.WorkerConcurrency
	if workers <= 0 {
		workers = 2
	}

	q.recoverPersistedJobs()
	q.refreshMetrics()

	for i := 0; i < workers; i++ {
		q.wg.Add(1)
		go q.workerLoop(ctx, i+1)
	}

	go func() {
		<-ctx.Done()
		q.mu.Lock()
		q.stopped = true
		q.cond.Broadcast()
		q.mu.Unlock()
	}()

	q.log.Info("persistent print queue started", "workers", workers, "spool_dir", q.spoolDir)
}

// Wait blocks until all workers have exited cleanly.
func (q *Queue) Wait() {
	q.wg.Wait()
}

// Depth returns the number of jobs waiting in the queue.
func (q *Queue) Depth() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending)
}

// SpoolBytes returns the total bytes currently occupied in the spool directory.
func (q *Queue) SpoolBytes() int64 {
	entries, err := os.ReadDir(q.spoolDir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if fi, err := e.Info(); err == nil {
			total += fi.Size()
		}
	}
	return total
}

// SpoolPath returns the canonical spool file path for a given job ID.
func (q *Queue) SpoolPath(jobID int) string {
	return filepath.Join(q.spoolDir, fmt.Sprintf("job-%d.pdf", jobID))
}

// Enqueue writes pdfData atomically to disk, marks the job as queued, and wakes a worker.
func (q *Queue) Enqueue(jobID int, pdfData []byte) error {
	path := q.SpoolPath(jobID)
	if err := atomicWriteFile(path, pdfData); err != nil {
		return fmt.Errorf("spool job %d: %w", jobID, err)
	}
	maxRetries := q.store.GetConfig().MaxJobRetries
	_, ok := q.store.UpdateJob(jobID, func(j *jobs.Job) {
		j.Status = jobs.StatusQueued
		j.OutputFormat = "application/pdf"
		j.OutputBytes = int64(len(pdfData))
		j.SpoolFile = path
		j.Error = ""
		if j.MaxRetries == 0 {
			j.MaxRetries = maxRetries
		}
	})
	if !ok {
		_ = os.Remove(path)
		return os.ErrNotExist
	}
	q.pushID(jobID)
	return nil
}

// Retry re-queues a failed or canceled job if its spool file is still present on disk.
func (q *Queue) Retry(jobID int) (jobs.Job, error) {
	j, ok := q.store.GetJob(jobID)
	if !ok {
		return jobs.Job{}, os.ErrNotExist
	}
	if j.Status != jobs.StatusFailed && j.Status != jobs.StatusCanceled {
		return j, errors.New("only failed or canceled jobs can be retried")
	}
	spoolPath := j.SpoolFile
	if spoolPath == "" {
		spoolPath = q.SpoolPath(jobID)
	}
	if _, err := os.Stat(spoolPath); err != nil {
		return j, fmt.Errorf("spool file no longer available: %w", err)
	}
	updated, _ := q.store.UpdateJob(jobID, func(rec *jobs.Job) {
		rec.Status = jobs.StatusQueued
		rec.Error = ""
		rec.SpoolFile = spoolPath
		rec.Attempts = 0
	})
	q.pushID(jobID)
	return updated, nil
}

// Cancel marks a pending/queued job as canceled and removes it from the waiting queue.
func (q *Queue) Cancel(jobID int) (jobs.Job, bool) {
	q.mu.Lock()
	for i, id := range q.pending {
		if id == jobID {
			q.pending = append(q.pending[:i], q.pending[i+1:]...)
			delete(q.queuedSet, jobID)
			break
		}
	}
	q.mu.Unlock()

	updated, found := q.store.UpdateJob(jobID, func(j *jobs.Job) {
		j.Status = jobs.StatusCanceled
		j.CompletedAt = time.Now().UTC()
	})
	if found {
		q.metrics.JobsCanceled.Add(1)
		q.removeSpool(updated.SpoolFile)
		q.refreshMetrics()
	}
	return updated, found
}

func (q *Queue) pushID(jobID int) {
	q.mu.Lock()
	if _, exists := q.queuedSet[jobID]; !exists {
		q.pending = append(q.pending, jobID)
		q.queuedSet[jobID] = struct{}{}
	}
	q.cond.Signal()
	q.mu.Unlock()
	q.refreshMetrics()
}

func (q *Queue) recoverPersistedJobs() {
	list := q.store.ListJobs("", 0)
	recovered := 0
	for i := len(list) - 1; i >= 0; i-- {
		j := list[i]
		if j.Status != jobs.StatusQueued && j.Status != jobs.StatusProcessing {
			continue
		}
		spoolPath := j.SpoolFile
		if spoolPath == "" {
			spoolPath = q.SpoolPath(j.ID)
		}
		if _, err := os.Stat(spoolPath); err != nil {
			q.store.UpdateJob(j.ID, func(rec *jobs.Job) {
				rec.Status = jobs.StatusFailed
				rec.Error = "spool file missing after restart"
				rec.CompletedAt = time.Now().UTC()
			})
			continue
		}
		q.store.UpdateJob(j.ID, func(rec *jobs.Job) {
			rec.Status = jobs.StatusQueued
			rec.SpoolFile = spoolPath
		})
		q.pushID(j.ID)
		recovered++
	}
	if recovered > 0 {
		q.log.Info("recovered persisted print jobs from spool", "count", recovered)
	}
}

func (q *Queue) nextRunnable() (int, string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for {
		for i, id := range q.pending {
			j, ok := q.store.GetJob(id)
			if !ok || j.Status != jobs.StatusQueued {
				q.pending = append(q.pending[:i], q.pending[i+1:]...)
				delete(q.queuedSet, id)
				return 0, "", false // signal retry loop
			}
			if q.printerLocked[j.PrinterID] {
				continue
			}
			q.pending = append(q.pending[:i], q.pending[i+1:]...)
			delete(q.queuedSet, id)
			q.printerLocked[j.PrinterID] = true
			return id, j.PrinterID, true
		}
		if q.stopped {
			return 0, "", false
		}
		q.cond.Wait()
	}
}

func (q *Queue) workerLoop(ctx context.Context, workerID int) {
	defer q.wg.Done()
	for {
		q.mu.Lock()
		stopped := q.stopped && len(q.pending) == 0
		q.mu.Unlock()
		if stopped || ctx.Err() != nil {
			return
		}
		jobID, printerID, ok := q.nextRunnable()
		if !ok {
			if ctx.Err() != nil {
				return
			}
			q.mu.Lock()
			done := q.stopped
			q.mu.Unlock()
			if done {
				return
			}
			continue
		}
		q.processJob(ctx, workerID, jobID)
		q.mu.Lock()
		delete(q.printerLocked, printerID)
		q.cond.Broadcast()
		q.mu.Unlock()
		q.refreshMetrics()
	}
}

func (q *Queue) processJob(ctx context.Context, workerID, jobID int) {
	j, ok := q.store.GetJob(jobID)
	if !ok {
		return
	}
	printer, ok := q.store.GetPrinter(j.PrinterID)
	if !ok {
		q.failFinal(jobID, j.SpoolFile, fmt.Errorf("printer %q not found", j.PrinterID), 0)
		return
	}
	spoolPath := j.SpoolFile
	if spoolPath == "" {
		spoolPath = q.SpoolPath(jobID)
	}
	pdfData, err := os.ReadFile(spoolPath)
	if err != nil {
		q.failFinal(jobID, spoolPath, fmt.Errorf("read spool file: %w", err), 0)
		return
	}

	start := time.Now()
	attempts := j.Attempts + 1
	q.store.UpdateJob(jobID, func(rec *jobs.Job) {
		rec.Status = jobs.StatusProcessing
		rec.Attempts = attempts
	})

	q.log.Info("processing queued job",
		"worker", workerID,
		"job_id", jobID,
		"printer", printer.ID,
		"attempt", attempts,
		"bytes", len(pdfData),
		"color_mode", j.Options.ColorMode,
		"quality", j.Options.PrintQuality,
	)

	res, sendErr := q.deliverer.Send(ctx, printer, j.Name, j.User, j.Options, pdfData)
	durMs := time.Since(start).Milliseconds()

	if sendErr == nil {
		q.metrics.JobsCompleted.Add(1)
		q.metrics.BytesSent.Add(res.BytesSent)
		q.metrics.JobDurationMsSum.Add(durMs)
		if res.UsedFallback {
			q.metrics.JobsFallbackRAW.Add(1)
		}
		q.store.UpdateJob(jobID, func(rec *jobs.Job) {
			rec.Status = jobs.StatusCompleted
			rec.BackendUsed = res.BackendUsed
			rec.UsedFallback = res.UsedFallback
			rec.RemoteJobID = res.RemoteJobID
			rec.RemoteMessage = res.RemoteMessage
			rec.CompletedAt = time.Now().UTC()
			rec.DurationMs = durMs
			rec.SpoolFile = ""
			rec.Error = ""
		})
		q.removeSpool(spoolPath)
		return
	}

	// If shutting down, leave job queued on disk for recovery on restart.
	if ctx.Err() != nil {
		q.store.UpdateJob(jobID, func(rec *jobs.Job) {
			rec.Status = jobs.StatusQueued
			rec.Error = "interrupted by shutdown: " + sendErr.Error()
		})
		return
	}

	maxRetries := j.MaxRetries
	if maxRetries <= 0 {
		maxRetries = q.store.GetConfig().MaxJobRetries
	}
	if attempts <= maxRetries {
		backoff := time.Duration(attempts*attempts) * 2 * time.Second
		q.metrics.JobsRetriesTotal.Add(1)
		q.log.Warn("job delivery failed; scheduling retry",
			"job_id", jobID,
			"attempt", attempts,
			"max_retries", maxRetries,
			"backoff", backoff.String(),
			"err", sendErr,
		)
		q.store.UpdateJob(jobID, func(rec *jobs.Job) {
			rec.Status = jobs.StatusQueued
			rec.Error = fmt.Sprintf("attempt %d failed: %v", attempts, sendErr)
		})
		go func() {
			t := time.NewTimer(backoff)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				q.pushID(jobID)
			}
		}()
		return
	}

	q.failFinal(jobID, spoolPath, sendErr, durMs)
}

func (q *Queue) failFinal(jobID int, spoolPath string, err error, durMs int64) {
	q.metrics.JobsFailed.Add(1)
	q.metrics.JobDurationMsSum.Add(durMs)
	q.log.Error("print job failed permanently", "job_id", jobID, "err", err)
	q.store.UpdateJob(jobID, func(rec *jobs.Job) {
		rec.Status = jobs.StatusFailed
		rec.Error = err.Error()
		rec.CompletedAt = time.Now().UTC()
		rec.DurationMs = durMs
		// Keep spool file briefly so the user can hit "Retry" from the Web UI.
		rec.SpoolFile = spoolPath
	})
}

func (q *Queue) removeSpool(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

func (q *Queue) refreshMetrics() {
	q.mu.Lock()
	depth := len(q.pending)
	q.mu.Unlock()
	q.metrics.QueueDepthGauge.Store(int64(depth))
	q.metrics.SpoolBytesGauge.Store(q.SpoolBytes())
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".spool-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o640); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
