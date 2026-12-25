package pdf

import (
	"bytes"
	"testing"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/raster"
)

func TestImagesToPDFWithNUp(t *testing.T) {
	pg := raster.PageImage{
		Width:      2,
		Height:     2,
		DPI:        72,
		Components: 3,
		Pixels:     []byte{255, 0, 0, 0, 255, 0, 0, 0, 255, 255, 255, 255},
	}
	pages := []raster.PageImage{pg, pg, pg, pg, pg}
	opts := jobs.Options{Media: "iso_a4_210x297mm", NumberUp: 4}

	out, sheets, err := ImagesToPDF(pages, opts)
	if err != nil {
		t.Fatalf("ImagesToPDF failed: %v", err)
	}
	if sheets != 2 {
		t.Fatalf("expected 2 sheets for 5 pages at 4-up, got %d", sheets)
	}
	if !bytes.HasPrefix(out, []byte("%PDF-1.4")) {
		t.Fatalf("output does not start with %%PDF-1.4")
	}
	if got := CountPDFPages(out); got != 2 {
		t.Fatalf("CountPDFPages got %d, want 2", got)
	}
}

func TestGenerateTestPage(t *testing.T) {
	out := GenerateTestPage("Lexmark CX517de", "192.168.1.50", jobs.Options{
		Media:       "iso_a4_210x297mm",
		MediaSource: "tray-1",
		ColorMode:   "color",
		Sides:       "two-sided-long-edge",
		Copies:      1,
		NumberUp:    1,
	})
	if !bytes.HasPrefix(out, []byte("%PDF-1.4")) {
		t.Fatalf("expected valid PDF header")
	}
	if !bytes.Contains(out, []byte("Lexmark CX517de")) {
		t.Fatalf("expected printer name in test page")
	}
}
