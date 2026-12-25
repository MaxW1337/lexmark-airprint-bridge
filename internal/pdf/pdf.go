package pdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/raster"
)

// MediaDimensions returns width and height in PDF points (1/72 inch) for standard IPP media names.
func MediaDimensions(media string) (float64, float64) {
	switch strings.ToLower(media) {
	case "iso_a5_148x210mm":
		return 419.53, 595.28
	case "iso_a6_105x148mm":
		return 297.64, 419.53
	case "iso_b5_176x250mm":
		return 498.90, 708.66
	case "na_letter_8.5x11in":
		return 612.0, 792.0
	case "na_legal_8.5x14in":
		return 612.0, 1008.0
	case "na_executive_7.25x10.5in":
		return 522.0, 756.0
	case "iso_dl_110x220mm":
		return 311.81, 623.62
	default: // iso_a4_210x297mm
		return 595.28, 841.89
	}
}

func nupGrid(n int) (cols, rows int) {
	switch n {
	case 2:
		return 2, 1
	case 4:
		return 2, 2
	case 6:
		return 3, 2
	case 9:
		return 3, 3
	case 16:
		return 4, 4
	default:
		return 1, 1
	}
}

// ImagesToPDF creates a valid PDF 1.4 document from raster/JPEG pages with full N-Up imposition.
func ImagesToPDF(pages []raster.PageImage, opts jobs.Options) ([]byte, int, error) {
	opts.Normalize()
	if len(pages) == 0 {
		return nil, 0, fmt.Errorf("no pages to render")
	}

	pageW, pageH := MediaDimensions(opts.Media)
	cols, rows := nupGrid(opts.NumberUp)
	if cols > rows {
		// Landscape orientation reads more naturally for 2-up / 6-up.
		pageW, pageH = pageH, pageW
	}
	perSheet := cols * rows
	sheetCount := (len(pages) + perSheet - 1) / perSheet

	type pdfObj struct {
		body []byte
	}
	objs := make([]pdfObj, 0, 2+sheetCount*2+len(pages))
	addObj := func(body []byte) int {
		objs = append(objs, pdfObj{body: body})
		return len(objs)
	}

	catalogID := addObj(nil) // #1
	pagesID := addObj(nil)   // #2

	// Create image XObjects.
	imgIDs := make([]int, len(pages))
	for i, pg := range pages {
		cs := "/DeviceRGB"
		if pg.Components == 1 {
			cs = "/DeviceGray"
		} else if pg.Components == 4 {
			cs = "/DeviceCMYK"
		}
		var stream []byte
		var filter string
		if len(pg.JPEG) > 0 {
			stream = pg.JPEG
			filter = "/DCTDecode"
		} else {
			var zbuf bytes.Buffer
			zw := zlib.NewWriter(&zbuf)
			_, _ = zw.Write(pg.Pixels)
			_ = zw.Close()
			stream = zbuf.Bytes()
			filter = "/FlateDecode"
		}
		var b bytes.Buffer
		fmt.Fprintf(&b, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8 /Filter %s /Length %d >>\nstream\n",
			pg.Width, pg.Height, cs, filter, len(stream))
		b.Write(stream)
		b.WriteString("\nendstream")
		imgIDs[i] = addObj(b.Bytes())
	}

	pageObjIDs := make([]int, 0, sheetCount)
	margin := 18.0
	if perSheet == 1 {
		margin = 0.0
	}
	gap := 8.0
	cellW := (pageW - 2*margin - float64(cols-1)*gap) / float64(cols)
	cellH := (pageH - 2*margin - float64(rows-1)*gap) / float64(rows)

	for s := 0; s < sheetCount; s++ {
		var content bytes.Buffer
		var resXObj strings.Builder
		resXObj.WriteString("<< ")

		start := s * perSheet
		end := start + perSheet
		if end > len(pages) {
			end = len(pages)
		}

		for idx := start; idx < end; idx++ {
			slot := idx - start
			c := slot % cols
			r := slot / cols
			x0 := margin + float64(c)*(cellW+gap)
			y0 := pageH - margin - float64(r+1)*cellH - float64(r)*gap

			pg := pages[idx]
			drawW, drawH := fitAspect(float64(pg.Width), float64(pg.Height), cellW, cellH)
			dx := x0 + (cellW-drawW)/2
			dy := y0 + (cellH-drawH)/2

			name := fmt.Sprintf("/Im%d", slot+1)
			fmt.Fprintf(&resXObj, "%s %d 0 R ", name, imgIDs[idx])
			fmt.Fprintf(&content, "q %.2f 0 0 %.2f %.2f %.2f cm %s Do Q\n", drawW, drawH, dx, dy, name)
		}
		resXObj.WriteString(">>")

		cBytes := content.Bytes()
		var cb bytes.Buffer
		fmt.Fprintf(&cb, "<< /Length %d >>\nstream\n", len(cBytes))
		cb.Write(cBytes)
		cb.WriteString("endstream")
		contentID := addObj(cb.Bytes())

		pBody := fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /XObject %s >> /Contents %d 0 R >>",
			pagesID, pageW, pageH, resXObj.String(), contentID)
		pageObjIDs = append(pageObjIDs, addObj([]byte(pBody)))
	}

	var kids strings.Builder
	for _, id := range pageObjIDs {
		fmt.Fprintf(&kids, "%d 0 R ", id)
	}
	objs[catalogID-1].body = []byte(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesID))
	objs[pagesID-1].body = []byte(fmt.Sprintf("<< /Type /Pages /Kids [ %s] /Count %d >>", kids.String(), len(pageObjIDs)))

	return serializePDF(objs), sheetCount, nil
}

func fitAspect(srcW, srcH, boxW, boxH float64) (float64, float64) {
	if srcW <= 0 || srcH <= 0 {
		return boxW, boxH
	}
	scale := boxW / srcW
	if srcH*scale > boxH {
		scale = boxH / srcH
	}
	return srcW * scale, srcH * scale
}

type rawObj struct {
	body []byte
}

func serializePDF[T interface{ ~struct{ body []byte } }](objs []T) []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, len(objs)+1)
	for i, o := range objs {
		offsets[i+1] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n", i+1)
		out.Write(struct{ body []byte }(o).body)
		out.WriteString("\nendobj\n")
	}
	xrefOffset := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n", len(objs)+1)
	out.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objs); i++ {
		fmt.Fprintf(&out, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xrefOffset)
	return out.Bytes()
}

// CountPDFPages estimates the number of pages in a PDF byte slice.
func CountPDFPages(data []byte) int {
	n := bytes.Count(data, []byte("/Type /Page")) - bytes.Count(data, []byte("/Type /Pages"))
	if n <= 0 {
		n = bytes.Count(data, []byte("/Type/Page")) - bytes.Count(data, []byte("/Type/Pages"))
	}
	if n <= 0 {
		return 1
	}
	return n
}

// GenerateTestPage creates a clean diagnostic PDF test page with color bars, grayscale ramp, and job metadata.
func GenerateTestPage(printerName, host string, opts jobs.Options) []byte {
	opts.Normalize()
	w, h := MediaDimensions(opts.Media)
	ts := time.Now().Format("2006-01-02 15:04:05 MST")

	var stream bytes.Buffer
	// Outer border
	fmt.Fprintf(&stream, "0.2 w 36 36 %.2f %.2f re S\n", w-72, h-72)
	// Header band
	fmt.Fprintf(&stream, "0.08 0.22 0.42 rg 36 %.2f %.2f 68 re f\n", h-104, w-72)
	// Header text
	fmt.Fprintf(&stream, "BT /F1 20 Tf 1 1 1 rg 52 %.2f Td (lexmark-airprint-bridge) Tj ET\n", h-68)
	fmt.Fprintf(&stream, "BT /F1 11 Tf 0.85 0.9 1 rg 52 %.2f Td (Testdruck / Diagnostic Page) Tj ET\n", h-88)

	// Metadata lines
	lines := []string{
		fmt.Sprintf("Drucker: %s", sanitizePDFText(printerName)),
		fmt.Sprintf("Zieladresse: %s", sanitizePDFText(host)),
		fmt.Sprintf("Zeitstempel: %s", ts),
		fmt.Sprintf("Papierformat: %s", opts.Media),
		fmt.Sprintf("Papierfach: %s", opts.MediaSource),
		fmt.Sprintf("Farbmodus: %s", opts.ColorMode),
		fmt.Sprintf("Duplex: %s", opts.Sides),
		fmt.Sprintf("Kopien: %d | N-Up: %d", opts.Copies, opts.NumberUp),
	}
	y := h - 148
	for _, line := range lines {
		fmt.Fprintf(&stream, "BT /F1 12 Tf 0.1 0.1 0.1 rg 52 %.2f Td (%s) Tj ET\n", y, line)
		y -= 22
	}

	// CMYK / RGB test color bars
	barY := y - 55
	barW := (w - 104) / 4
	colors := []string{
		"0 0.68 0.94 rg", // Cyan-like
		"0.92 0 0.55 rg", // Magenta-like
		"1 0.95 0 rg",    // Yellow
		"0 0 0 rg",       // Black
	}
	for i, c := range colors {
		fmt.Fprintf(&stream, "%s %.2f %.2f %.2f 40 re f\n", c, 52+float64(i)*barW, barY, barW-4)
	}

	// Grayscale ramp
	grayY := barY - 58
	steps := 10
	sw := (w - 104) / float64(steps)
	for i := 0; i < steps; i++ {
		g := float64(i) / float64(steps-1)
		fmt.Fprintf(&stream, "%.2f g %.2f %.2f %.2f 32 re f\n", g, 52+float64(i)*sw, grayY, sw-2)
	}

	sBytes := stream.Bytes()
	objs := []rawObj{
		{body: []byte("<< /Type /Catalog /Pages 2 0 R >>")},
		{body: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")},
		{body: []byte(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>", w, h))},
		{body: []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")},
		{body: []byte(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(sBytes), string(sBytes)))},
	}
	return serializePDF(objs)
}

func sanitizePDFText(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "(", "\\(")
	s = strings.ReplaceAll(s, ")", "\\)")
	return s
}
