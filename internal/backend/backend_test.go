package backend

import (
	"strings"
	"testing"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
)

func TestBuildPJLHeader(t *testing.T) {
	p := config.PrinterConfig{
		Trays: config.DefaultTrays(),
	}
	hdr := string(BuildPJLHeader(p, "Test", jobs.Options{
		Copies:       3,
		Sides:        "two-sided-short-edge",
		ColorMode:    "monochrome",
		MediaSource:  "tray-2",
		PrintQuality: 5,
	}))
	for _, want := range []string{
		"@PJL SET COPIES = 3",
		"@PJL SET DUPLEX = ON",
		"@PJL SET BINDING = SHORTEDGE",
		"@PJL SET RESOLUTION = 1200",
		"@PJL SET ECONOMODE = OFF",
		"@PJL SET RENDERMODE = GRAYSCALE",
		"@PJL SET MEDIASOURCE = TRAY2",
		"@PJL ENTER LANGUAGE = PDF",
	} {
		if !strings.Contains(hdr, want) {
			t.Errorf("expected %q in PJL header:\n%s", want, hdr)
		}
	}
}
