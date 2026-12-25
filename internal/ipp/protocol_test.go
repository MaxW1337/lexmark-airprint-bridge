package ipp

import (
	"bytes"
	"testing"
)

func TestMessageRoundTrip(t *testing.T) {
	req := Message{
		VersionMajor: 2,
		VersionMinor: 0,
		OperationID:  OpPrintJob,
		RequestID:    42,
		Groups: []Group{
			{
				Tag: TagOperationAttrs,
				Attributes: []Attribute{
					AttrCharset("attributes-charset", "utf-8"),
					AttrLang("attributes-natural-language", "de"),
					AttrURI("printer-uri", "ipp://localhost:8631/ipp/print/cx517de"),
					AttrName("job-name", "Rechnung.pdf"),
					AttrMime("document-format", "application/pdf"),
				},
			},
			{
				Tag: TagJobAttrs,
				Attributes: []Attribute{
					AttrInt("copies", 2),
					AttrInt("number-up", 4),
					AttrKeyword("sides", "two-sided-long-edge"),
					AttrKeyword("media-source", "tray-2"),
					AttrBool("page-delivery", true),
				},
			},
		},
		Data: []byte("%PDF-1.4\nhello"),
	}

	encoded := req.Encode()
	got, err := ParseMessage(bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("ParseMessage failed: %v", err)
	}
	if got.OperationID != OpPrintJob || got.RequestID != 42 {
		t.Fatalf("unexpected header: op=%#x reqID=%d", got.OperationID, got.RequestID)
	}
	if v, ok := got.GetString("job-name"); !ok || v != "Rechnung.pdf" {
		t.Fatalf("unexpected job-name: %q (%v)", v, ok)
	}
	if v, ok := got.GetInt("copies"); !ok || v != 2 {
		t.Fatalf("unexpected copies: %d (%v)", v, ok)
	}
	if v, ok := got.GetInt("number-up"); !ok || v != 4 {
		t.Fatalf("unexpected number-up: %d (%v)", v, ok)
	}
	if !bytes.Equal(got.Data, req.Data) {
		t.Fatalf("unexpected payload: %q", got.Data)
	}
}
