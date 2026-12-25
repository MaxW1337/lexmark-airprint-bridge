package mdns

import (
	"net"
	"testing"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
)

func TestAnnouncementRoundTrip(t *testing.T) {
	p := config.PrinterConfig{
		ID:             "lexmark-cx517de",
		UUID:           "12345678-1234-4123-8123-1234567890ab",
		Name:           "Lexmark CX517de",
		Model:          "Lexmark CX517de",
		SupportsColor:  true,
		SupportsDuplex: true,
	}
	pkt := BuildAnnouncement(p, 8631, 8080, "bridge", net.IPv4(192, 168, 1, 10), 120)
	msg, err := ParseMessage(pkt)
	if err != nil {
		t.Fatalf("ParseMessage failed: %v", err)
	}
	if len(msg.Answers) < 4 {
		t.Fatalf("expected >=4 answer records, got %d", len(msg.Answers))
	}
	var foundTXT map[string]string
	for _, rr := range msg.Answers {
		if rr.Type == TypeTXT {
			foundTXT = ParseTXTMap(rr.TXT)
		}
	}
	if foundTXT == nil {
		t.Fatalf("TXT record not found in announcement")
	}
	if foundTXT["rp"] != "ipp/print/lexmark-cx517de" {
		t.Errorf("unexpected rp=%q", foundTXT["rp"])
	}
	if foundTXT["color"] != "T" || foundTXT["duplex"] != "T" {
		t.Errorf("unexpected color/duplex: %v", foundTXT)
	}
}
