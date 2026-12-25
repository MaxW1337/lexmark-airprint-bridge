package raster

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestDecodeURFSimple(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("UNIRAST\x00")
	_ = binary.Write(&buf, binary.BigEndian, uint32(1)) // 1 page

	hdr := make([]byte, 32)
	hdr[0] = 24                                 // 24 bpp (RGB)
	hdr[1] = 1                                  // sRGB
	binary.BigEndian.PutUint32(hdr[12:16], 2)   // width
	binary.BigEndian.PutUint32(hdr[16:20], 2)   // height
	binary.BigEndian.PutUint32(hdr[20:24], 300) // dpi
	buf.Write(hdr)

	// Line repeat = 1 (byte 1 => 2 identical lines), repeat pixel 2x (byte 1), RGB(255,0,0)
	buf.Write([]byte{1, 1, 255, 0, 0})

	pages, err := DecodeURF(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodeURF failed: %v", err)
	}
	if len(pages) != 1 || pages[0].Width != 2 || pages[0].Height != 2 || pages[0].Components != 3 {
		t.Fatalf("unexpected page: %+v", pages)
	}
	if pages[0].Pixels[0] != 255 || pages[0].Pixels[1] != 0 || pages[0].Pixels[2] != 0 {
		t.Fatalf("unexpected pixel[0]: %v", pages[0].Pixels[:3])
	}
}

func TestDecodePWGSimple(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("RaS2")
	hdr := make([]byte, 1796)
	binary.BigEndian.PutUint32(hdr[276:280], 300) // HWResolution X
	binary.BigEndian.PutUint32(hdr[372:376], 2)   // Width
	binary.BigEndian.PutUint32(hdr[376:380], 1)   // Height
	binary.BigEndian.PutUint32(hdr[384:388], 8)   // BitsPerColor
	binary.BigEndian.PutUint32(hdr[388:392], 8)   // BitsPerPixel
	binary.BigEndian.PutUint32(hdr[400:404], 18)  // SGRAY
	buf.Write(hdr)

	// Line repeat = 0 (1 line), literal 2 pixels: code = 257-2 = 255, values 0x10, 0x20
	buf.Write([]byte{0, 255, 0x10, 0x20})

	pages, err := DecodePWG(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodePWG failed: %v", err)
	}
	if len(pages) != 1 || pages[0].Components != 1 {
		t.Fatalf("unexpected PWG page: %+v", pages)
	}
	if !bytes.Equal(pages[0].Pixels, []byte{0x10, 0x20}) {
		t.Fatalf("unexpected pixels: %v", pages[0].Pixels)
	}
}

func TestDetectFormat(t *testing.T) {
	cases := []struct {
		name string
		hint string
		data []byte
		want string
	}{
		{"pdf", "", []byte("%PDF-1.7\n"), "application/pdf"},
		{"urf", "", []byte("UNIRAST\x00\x00\x00\x00\x01"), "image/urf"},
		{"pwg", "", []byte("RaS2"), "image/pwg-raster"},
		{"jpeg", "", []byte{0xFF, 0xD8, 0xFF, 0xE0}, "image/jpeg"},
		{"hint", "application/pdf", []byte("unknown"), "application/pdf"},
	}
	for _, tc := range cases {
		if got := DetectFormat(tc.hint, tc.data); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
