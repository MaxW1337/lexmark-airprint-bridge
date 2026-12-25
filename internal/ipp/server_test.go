package ipp

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/metrics"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/store"
)

type captureQueue struct {
	enqueuedID int
	data       []byte
}

func (c *captureQueue) Enqueue(jobID int, pdfData []byte) error {
	c.enqueuedID = jobID
	c.data = append([]byte(nil), pdfData...)
	return nil
}

func (c *captureQueue) Cancel(jobID int) (jobs.Job, bool) {
	return jobs.Job{ID: jobID, Status: jobs.StatusCanceled}, true
}

func TestCreateJobThenSendDocumentPreservesOptions(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Printers = []config.PrinterConfig{
		{ID: "lexmark-cx517de", Name: "Lexmark CX517de", Host: "192.168.13.8", Enabled: true, SupportsColor: true, SupportsDuplex: true},
	}
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	cq := &captureQueue{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewServer(log, st, &metrics.Registry{}, cq)

	// 1. Create-Job with monochrome + high quality (5).
	createMsg := Message{
		VersionMajor: 2,
		VersionMinor: 0,
		OperationID:  OpCreateJob,
		RequestID:    1,
		Groups: []Group{
			{Tag: TagOperationAttrs, Attributes: []Attribute{
				AttrCharset("attributes-charset", "utf-8"),
				AttrLang("attributes-natural-language", "en"),
				AttrName("job-name", "Foto"),
				AttrName("requesting-user-name", "mobile"),
			}},
			{Tag: TagJobAttrs, Attributes: []Attribute{
				AttrKeyword("print-color-mode", "monochrome"),
				AttrEnum("print-quality", 5),
				AttrInt("copies", 2),
			}},
		},
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/ipp/print/lexmark-cx517de", bytes.NewReader(createMsg.Encode())))
	createResp, err := ParseMessage(rec.Body)
	if err != nil {
		t.Fatalf("parse Create-Job response: %v", err)
	}
	jobID, ok := createResp.GetInt("job-id")
	if !ok || jobID <= 0 {
		t.Fatalf("missing job-id in Create-Job response")
	}

	// 2. Send-Document referencing job-id without repeating print-color-mode or print-quality.
	sendMsg := Message{
		VersionMajor: 2,
		VersionMinor: 0,
		OperationID:  OpSendDocument,
		RequestID:    2,
		Groups: []Group{
			{Tag: TagOperationAttrs, Attributes: []Attribute{
				AttrCharset("attributes-charset", "utf-8"),
				AttrLang("attributes-natural-language", "en"),
				AttrInt("job-id", jobID),
				AttrMime("document-format", "application/pdf"),
			}},
		},
		Data: []byte("%PDF-1.4\nphoto-data"),
	}
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/ipp/print/lexmark-cx517de", bytes.NewReader(sendMsg.Encode())))
	if rec2.Code != http.StatusOK {
		t.Fatalf("Send-Document HTTP status %d", rec2.Code)
	}
	if cq.enqueuedID != int(jobID) {
		t.Fatalf("expected enqueued job %d, got %d (must reuse Create-Job record!)", jobID, cq.enqueuedID)
	}
	saved, ok := st.GetJob(int(jobID))
	if !ok {
		t.Fatalf("job %d not found in store", jobID)
	}
	if saved.Options.ColorMode != "monochrome" {
		t.Errorf("lost monochrome color mode: got %q", saved.Options.ColorMode)
	}
	if saved.Options.PrintQuality != 5 {
		t.Errorf("lost high print quality: got %d", saved.Options.PrintQuality)
	}
	if saved.Options.Copies != 2 {
		t.Errorf("lost copies: got %d", saved.Options.Copies)
	}
	if saved.Name != "Foto" {
		t.Errorf("lost job name: got %q", saved.Name)
	}
}
