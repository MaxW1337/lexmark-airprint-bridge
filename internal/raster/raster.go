package raster

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// PageImage represents a decoded raster page or an embedded JPEG ready for PDF packaging.
type PageImage struct {
	Width      int
	Height     int
	DPI        int
	Components int    // 1 = DeviceGray, 3 = DeviceRGB
	Pixels     []byte // raw RGB/Gray pixels (if JPEG is empty)
	JPEG       []byte // raw JPEG bytes (embedded directly with DCTDecode)
}

// DecodeURF decodes an Apple Raster (image/urf) document starting with "UNIRAST\x00".
func DecodeURF(data []byte) ([]PageImage, error) {
	if len(data) < 12 {
		return nil, errors.New("urf data too short")
	}
	if string(data[0:8]) != "UNIRAST\x00" {
		return nil, errors.New("invalid urf header (expected UNIRAST)")
	}
	pageCount := int(binary.BigEndian.Uint32(data[8:12]))
	off := 12
	var pages []PageImage

	for p := 0; (pageCount == 0 || p < pageCount) && off < len(data); p++ {
		if off+32 > len(data) {
			break
		}
		bpp := int(data[off])
		colorSpace := data[off+1]
		width := int(binary.BigEndian.Uint32(data[off+12 : off+16]))
		height := int(binary.BigEndian.Uint32(data[off+16 : off+20]))
		dpi := int(binary.BigEndian.Uint32(data[off+20 : off+24]))
		off += 32

		if width <= 0 || height <= 0 || width > 20000 || height > 20000 {
			return nil, fmt.Errorf("invalid urf page dimensions %dx%d", width, height)
		}
		if dpi <= 0 {
			dpi = 300
		}
		bytesPerPixel := bpp / 8
		if bytesPerPixel <= 0 {
			bytesPerPixel = 3
		}
		comps := 3
		if colorSpace == 0 || bytesPerPixel == 1 {
			comps = 1
		}

		pixels, nextOff, err := decodePackBitsLines(data, off, width, height, bytesPerPixel, comps)
		if err != nil {
			return nil, fmt.Errorf("decode urf page %d: %w", p+1, err)
		}
		off = nextOff
		pages = append(pages, PageImage{
			Width:      width,
			Height:     height,
			DPI:        dpi,
			Components: comps,
			Pixels:     pixels,
		})
	}
	if len(pages) == 0 {
		return nil, errors.New("urf contains no pages")
	}
	return pages, nil
}

// DecodePWG decodes a PWG Raster (image/pwg-raster) document starting with "RaS2".
func DecodePWG(data []byte) ([]PageImage, error) {
	if len(data) < 4+1796 {
		return nil, errors.New("pwg-raster data too short")
	}
	if string(data[0:4]) != "RaS2" {
		return nil, errors.New("invalid pwg-raster sync word (expected RaS2)")
	}
	off := 4
	var pages []PageImage

	for off+1796 <= len(data) {
		hdr := data[off : off+1796]
		off += 1796

		hwResX := int(binary.BigEndian.Uint32(hdr[276:280]))
		width := int(binary.BigEndian.Uint32(hdr[372:376]))
		height := int(binary.BigEndian.Uint32(hdr[376:380]))
		bitsPerColor := int(binary.BigEndian.Uint32(hdr[384:388]))
		bitsPerPixel := int(binary.BigEndian.Uint32(hdr[388:392]))
		colorSpace := binary.BigEndian.Uint32(hdr[400:404])

		if width <= 0 || height <= 0 || width > 20000 || height > 20000 {
			break
		}
		if hwResX <= 0 {
			hwResX = 300
		}
		bytesPerPixel := bitsPerPixel / 8
		if bytesPerPixel <= 0 {
			if bitsPerColor == 8 {
				bytesPerPixel = 3
			} else {
				bytesPerPixel = 1
			}
		}
		comps := 3
		// PWG ColorSpace: 0=W, 1=RGB, 3=BLACK, 18=SGRAY, 19=SRGB
		if colorSpace == 0 || colorSpace == 3 || colorSpace == 18 || bytesPerPixel == 1 {
			comps = 1
		}

		pixels, nextOff, err := decodePackBitsLines(data, off, width, height, bytesPerPixel, comps)
		if err != nil {
			return nil, fmt.Errorf("decode pwg page %d: %w", len(pages)+1, err)
		}
		off = nextOff
		pages = append(pages, PageImage{
			Width:      width,
			Height:     height,
			DPI:        hwResX,
			Components: comps,
			Pixels:     pixels,
		})
	}
	if len(pages) == 0 {
		return nil, errors.New("pwg-raster contains no pages")
	}
	return pages, nil
}

// decodePackBitsLines decodes the shared line-repeat + pixel PackBits RLE used by URF and PWG Raster.
func decodePackBitsLines(data []byte, off, width, height, srcBPP, dstComps int) ([]byte, int, error) {
	dstRowLen := width * dstComps
	out := make([]byte, height*dstRowLen)
	row := make([]byte, width*srcBPP)

	for y := 0; y < height; {
		if off >= len(data) {
			// Fill remainder with white if stream ended early.
			for yy := y; yy < height; yy++ {
				fillWhite(out[yy*dstRowLen : (yy+1)*dstRowLen])
			}
			return out, off, nil
		}
		lineRepeat := int(data[off]) + 1
		off++

		col := 0
		for col < width {
			if off >= len(data) {
				break
			}
			code := int(data[off])
			off++
			switch {
			case code == 0x80:
				// Fill remainder of line with white (0xFF).
				for col < width {
					base := col * srcBPP
					for c := 0; c < srcBPP; c++ {
						row[base+c] = 0xFF
					}
					col++
				}
			case code < 0x80:
				// Repeat the next pixel (code + 1) times.
				count := code + 1
				if off+srcBPP > len(data) {
					return nil, off, errors.New("truncated RLE repeat pixel")
				}
				px := data[off : off+srcBPP]
				off += srcBPP
				for i := 0; i < count && col < width; i++ {
					copy(row[col*srcBPP:], px)
					col++
				}
			default:
				// Copy (257 - code) literal pixels.
				count := 257 - code
				need := count * srcBPP
				if off+need > len(data) {
					return nil, off, errors.New("truncated RLE literal pixels")
				}
				for i := 0; i < count && col < width; i++ {
					copy(row[col*srcBPP:], data[off:off+srcBPP])
					off += srcBPP
					col++
				}
			}
		}

		for r := 0; r < lineRepeat && y < height; r++ {
			dst := out[y*dstRowLen : (y+1)*dstRowLen]
			convertRow(dst, row, width, srcBPP, dstComps)
			y++
		}
	}
	return out, off, nil
}

func convertRow(dst, src []byte, width, srcBPP, dstComps int) {
	if srcBPP == dstComps {
		copy(dst, src)
		return
	}
	for x := 0; x < width; x++ {
		s := src[x*srcBPP : (x+1)*srcBPP]
		d := dst[x*dstComps : (x+1)*dstComps]
		if dstComps == 1 {
			d[0] = s[0]
		} else {
			if srcBPP == 1 {
				d[0], d[1], d[2] = s[0], s[0], s[0]
			} else if srcBPP >= 3 {
				d[0], d[1], d[2] = s[0], s[1], s[2]
			}
		}
	}
}

func fillWhite(b []byte) {
	for i := range b {
		b[i] = 0xFF
	}
}

// ParseJPEGDimensions extracts width, height, and component count from a JPEG stream.
func ParseJPEGDimensions(data []byte) (width, height, components int, err error) {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 0, 0, 0, errors.New("not a JPEG stream")
	}
	off := 2
	for off+4 <= len(data) {
		if data[off] != 0xFF {
			off++
			continue
		}
		marker := data[off+1]
		off += 2
		if marker == 0xD8 || marker == 0xD9 || marker == 0x00 {
			continue
		}
		if off+2 > len(data) {
			break
		}
		segLen := int(binary.BigEndian.Uint16(data[off : off+2]))
		if segLen < 2 || off+segLen > len(data) {
			break
		}
		// SOF0..SOF3, SOF5..SOF7, SOF9..SOF11, SOF13..SOF15
		if (marker >= 0xC0 && marker <= 0xC3) || (marker >= 0xC5 && marker <= 0xC7) ||
			(marker >= 0xC9 && marker <= 0xCB) || (marker >= 0xCD && marker <= 0xCF) {
			if segLen >= 8 {
				height = int(binary.BigEndian.Uint16(data[off+3 : off+5]))
				width = int(binary.BigEndian.Uint16(data[off+5 : off+7]))
				components = int(data[off+7])
				if components != 1 && components != 3 && components != 4 {
					components = 3
				}
				return width, height, components, nil
			}
		}
		off += segLen
	}
	return 0, 0, 0, errors.New("JPEG SOF marker not found")
}

// DetectFormat inspects magic bytes and MIME hint to normalize the document format.
func DetectFormat(mimeHint string, data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "application/pdf"
	case bytes.HasPrefix(data, []byte("UNIRAST\x00")):
		return "image/urf"
	case bytes.HasPrefix(data, []byte("RaS2")):
		return "image/pwg-raster"
	case len(data) >= 2 && data[0] == 0xFF && data[1] == 0xD8:
		return "image/jpeg"
	}
	if mimeHint != "" {
		return mimeHint
	}
	return "application/octet-stream"
}
