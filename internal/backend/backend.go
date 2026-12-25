package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/ipp"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
)

// Result describes the outcome of sending a document to the physical printer.
type Result struct {
	BackendUsed   string
	UsedFallback  bool
	BytesSent     int64
	RemoteJobID   int
	RemoteMessage string
}

// Client delivers print jobs to a Lexmark printer via IPP (631) or RAW/JetDirect (9100).
type Client struct {
	httpClient *http.Client
}

// NewClient constructs a backend delivery client with HTTP keep-alive pooling for large photos.
func NewClient() *Client {
	tr := &http.Transport{
		MaxIdleConns:        20,
		MaxIdleConnsPerHost: 10,
		IdleConnTimeout:     90 * time.Second,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}
	return &Client{
		httpClient: &http.Client{
			Transport: tr,
			Timeout:   120 * time.Second,
		},
	}
}

// Send delivers pdfData to printer using the configured mode and optional IPP→RAW fallback.
func (c *Client) Send(ctx context.Context, p config.PrinterConfig, jobName, user string, opts jobs.Options, pdfData []byte) (Result, error) {
	if p.Host == "" {
		return Result{}, errors.New("printer host is empty")
	}
	opts.Normalize()

	if p.BackendMode == config.BackendRAW {
		return c.sendRAW(ctx, p, jobName, opts, pdfData, false)
	}

	res, err := c.sendIPP(ctx, p, jobName, user, opts, pdfData)
	if err == nil {
		return res, nil
	}
	if !p.FallbackToRAW {
		return res, err
	}

	rawRes, rawErr := c.sendRAW(ctx, p, jobName, opts, pdfData, true)
	if rawErr != nil {
		return Result{}, fmt.Errorf("ipp failed (%v) and raw fallback failed (%w)", err, rawErr)
	}
	rawRes.RemoteMessage = fmt.Sprintf("fallback after IPP error: %v", err)
	return rawRes, nil
}

func (c *Client) sendIPP(ctx context.Context, p config.PrinterConfig, jobName, user string, opts jobs.Options, pdfData []byte) (Result, error) {
	port := p.IPPPort
	if port <= 0 {
		port = 631
	}
	path := p.IPPPath
	if path == "" {
		path = "/ipp/print"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	printerURI := fmt.Sprintf("ipp://%s:%d%s", p.Host, port, path)
	httpURL := fmt.Sprintf("http://%s:%d%s", p.Host, port, path)

	if user == "" {
		user = "airprint-bridge"
	}
	if jobName == "" {
		jobName = "AirPrint Job"
	}

	opAttrs := []ipp.Attribute{
		ipp.AttrCharset("attributes-charset", "utf-8"),
		ipp.AttrLang("attributes-natural-language", "en"),
		ipp.AttrURI("printer-uri", printerURI),
		ipp.AttrName("requesting-user-name", user),
		ipp.AttrName("job-name", jobName),
		ipp.AttrMime("document-format", "application/pdf"),
	}

	resDPI := resolutionForQuality(opts.PrintQuality)
	jobAttrs := []ipp.Attribute{
		ipp.AttrInt("copies", int32(opts.Copies)),
		ipp.AttrKeyword("sides", opts.Sides),
		ipp.AttrKeyword("print-color-mode", opts.ColorMode),
		ipp.AttrKeyword("media", opts.Media),
		ipp.AttrEnum("print-quality", int32(opts.PrintQuality)),
		ipp.AttrResolution("printer-resolution", resDPI, resDPI, 3),
	}
	// Lexmark CX517de firmware may honor output-mode when print-color-mode is ignored.
	if opts.ColorMode == "monochrome" {
		jobAttrs = append(jobAttrs, ipp.AttrKeyword("output-mode", "monochrome"))
	} else if opts.ColorMode == "color" {
		jobAttrs = append(jobAttrs, ipp.AttrKeyword("output-mode", "color"))
	}
	if src := resolveIPPSource(p, opts.MediaSource); src != "" && src != "auto" {
		jobAttrs = append(jobAttrs, ipp.AttrKeyword("media-source", src))
	}

	msg := ipp.Message{
		VersionMajor: 2,
		VersionMinor: 0,
		OperationID:  ipp.OpPrintJob,
		RequestID:    1,
		Groups: []ipp.Group{
			{Tag: ipp.TagOperationAttrs, Attributes: opAttrs},
			{Tag: ipp.TagJobAttrs, Attributes: jobAttrs},
		},
		Data: pdfData,
	}

	payload := msg.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, httpURL, bytes.NewReader(payload))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/ipp")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("ipp post %s: %w", httpURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Result{}, fmt.Errorf("ipp http status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	ippResp, err := ipp.ParseMessage(resp.Body)
	if err != nil {
		return Result{}, fmt.Errorf("parse ipp response: %w", err)
	}
	if ippResp.OperationID > 0x00FF {
		msgTxt, _ := ippResp.GetString("status-message")
		return Result{}, fmt.Errorf("ipp status 0x%04x: %s", ippResp.OperationID, msgTxt)
	}
	remoteID, _ := ippResp.GetInt("job-id")
	remoteMsg, _ := ippResp.GetString("job-state-message")
	return Result{
		BackendUsed:   string(config.BackendIPP),
		BytesSent:     int64(len(payload)),
		RemoteJobID:   int(remoteID),
		RemoteMessage: remoteMsg,
	}, nil
}

func (c *Client) sendRAW(ctx context.Context, p config.PrinterConfig, jobName string, opts jobs.Options, pdfData []byte, fallback bool) (Result, error) {
	port := p.RAWPort
	if port <= 0 {
		port = 9100
	}
	addr := net.JoinHostPort(p.Host, strconv.Itoa(port))
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return Result{}, fmt.Errorf("raw connect %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetWriteDeadline(time.Now().Add(60 * time.Second))

	header := BuildPJLHeader(p, jobName, opts)
	footer := []byte("\x1b%-12345X@PJL EOJ\r\n\x1b%-12345X")

	var total int64
	for _, chunk := range [][]byte{header, pdfData, footer} {
		n, err := conn.Write(chunk)
		total += int64(n)
		if err != nil {
			return Result{}, fmt.Errorf("raw write %s: %w", addr, err)
		}
	}
	return Result{
		BackendUsed:  string(config.BackendRAW),
		UsedFallback: fallback,
		BytesSent:    total,
	}, nil
}

// BuildPJLHeader constructs a Lexmark-compatible PJL wrapper header for RAW port 9100 PDF jobs.
func BuildPJLHeader(p config.PrinterConfig, jobName string, opts jobs.Options) []byte {
	var b strings.Builder
	b.WriteString("\x1b%-12345X@PJL JOB")
	if jobName != "" {
		safe := strings.ReplaceAll(jobName, "\"", "'")
		fmt.Fprintf(&b, " NAME=\"%s\"", safe)
	}
	b.WriteString("\r\n")
	fmt.Fprintf(&b, "@PJL SET COPIES = %d\r\n", opts.Copies)
	switch opts.Sides {
	case "two-sided-long-edge":
		b.WriteString("@PJL SET DUPLEX = ON\r\n@PJL SET BINDING = LONGEDGE\r\n")
	case "two-sided-short-edge":
		b.WriteString("@PJL SET DUPLEX = ON\r\n@PJL SET BINDING = SHORTEDGE\r\n")
	default:
		b.WriteString("@PJL SET DUPLEX = OFF\r\n")
	}
	resDPI := resolutionForQuality(opts.PrintQuality)
	fmt.Fprintf(&b, "@PJL SET RESOLUTION = %d\r\n", resDPI)
	if opts.PrintQuality >= 5 {
		b.WriteString("@PJL SET ECONOMODE = OFF\r\n")
	}
	if opts.ColorMode == "monochrome" {
		b.WriteString("@PJL SET RENDERMODE = GRAYSCALE\r\n")
	} else {
		b.WriteString("@PJL SET RENDERMODE = COLOR\r\n")
	}
	if src := resolvePJLSource(p, opts.MediaSource); src != "" && src != "AUTO" {
		fmt.Fprintf(&b, "@PJL SET MEDIASOURCE = %s\r\n", src)
	}
	b.WriteString("@PJL ENTER LANGUAGE = PDF\r\n")
	return []byte(b.String())
}

func resolutionForQuality(q int) int32 {
	switch q {
	case 3:
		return 300
	case 5:
		return 1200
	default:
		return 600
	}
}

func resolveIPPSource(p config.PrinterConfig, source string) string {
	if source == "" || source == "auto" {
		return "auto"
	}
	for _, t := range p.Trays {
		if strings.EqualFold(t.ID, source) || strings.EqualFold(t.IPPSource, source) {
			if t.IPPSource != "" {
				return t.IPPSource
			}
			return t.ID
		}
	}
	return source
}

func resolvePJLSource(p config.PrinterConfig, source string) string {
	if source == "" || source == "auto" {
		return "AUTO"
	}
	for _, t := range p.Trays {
		if strings.EqualFold(t.ID, source) || strings.EqualFold(t.IPPSource, source) {
			if t.PJLSource != "" {
				return t.PJLSource
			}
		}
	}
	switch strings.ToLower(source) {
	case "tray-1", "main":
		return "TRAY1"
	case "tray-2":
		return "TRAY2"
	case "manual":
		return "MANUAL"
	case "bypass", "by-pass-tray":
		return "MPFEEDER"
	default:
		return strings.ToUpper(source)
	}
}
