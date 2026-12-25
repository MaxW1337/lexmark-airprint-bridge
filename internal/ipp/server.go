package ipp

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/metrics"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/pdf"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/raster"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/store"
)

// Enqueuer persists a prepared PDF into the background print queue.
type Enqueuer interface {
	Enqueue(jobID int, pdfData []byte) error
	Cancel(jobID int) (jobs.Job, bool)
}

// Server handles incoming AirPrint / IPP/2.0 requests.
type Server struct {
	log     *slog.Logger
	store   *store.Store
	metrics *metrics.Registry
	queue   Enqueuer
}

// NewServer creates a new IPP/AirPrint HTTP handler backed by a persistent queue.
func NewServer(log *slog.Logger, st *store.Store, m *metrics.Registry, q Enqueuer) *Server {
	return &Server{
		log:     log.With("component", "ipp-server"),
		store:   st,
		metrics: m,
		queue:   q,
	}
}

// ServeHTTP handles POST requests to /ipp/print/{printerID} (or /ipp/print).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.metrics.IPPRequestsTotal.Add(1)
	s.metrics.ActiveIPPRequests.Add(1)
	defer s.metrics.ActiveIPPRequests.Add(-1)

	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	maxMB := s.store.GetConfig().MaxUploadMB
	if maxMB <= 0 {
		maxMB = 128
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(maxMB)*1024*1024)

	req, err := ParseMessage(r.Body)
	if err != nil {
		s.log.Warn("invalid IPP request", "remote", r.RemoteAddr, "err", err)
		http.Error(w, "invalid ipp request", http.StatusBadRequest)
		return
	}

	printer, ok := s.resolvePrinter(r.URL.Path)
	if !ok {
		writeIPP(w, NewResponse(req, StatusClientNotFound))
		return
	}

	switch req.OperationID {
	case OpGetPrinterAttributes:
		s.handleGetPrinterAttributes(w, req, printer)
	case OpValidateJob:
		writeIPP(w, NewResponse(req, StatusOK))
	case OpCreateJob:
		s.handleCreateJob(w, r.RemoteAddr, req, printer)
	case OpSendDocument:
		s.handleSendDocument(w, r.RemoteAddr, req, printer)
	case OpPrintJob:
		s.handlePrintJob(w, r.RemoteAddr, req, printer)
	case OpGetJobAttributes:
		s.handleGetJobAttributes(w, req)
	case OpGetJobs:
		s.handleGetJobs(w, req, printer)
	case OpCancelJob:
		s.handleCancelJob(w, req)
	default:
		writeIPP(w, NewResponse(req, StatusServerOpNotSupported))
	}
}

func (s *Server) resolvePrinter(path string) (config.PrinterConfig, bool) {
	trimmed := strings.TrimPrefix(path, "/ipp/print")
	trimmed = strings.Trim(trimmed, "/")
	if trimmed != "" {
		return s.store.GetPrinter(trimmed)
	}
	cfg := s.store.GetConfig()
	for _, p := range cfg.Printers {
		if p.Enabled {
			return p, true
		}
	}
	return config.PrinterConfig{}, false
}

func (s *Server) handleGetPrinterAttributes(w http.ResponseWriter, req Message, p config.PrinterConfig) {
	cfg := s.store.GetConfig()
	uri := fmt.Sprintf("ipp://localhost:%d/ipp/print/%s", cfg.IPPPort, p.ID)

	media := p.MediaSupported
	if len(media) == 0 {
		media = config.DefaultMedia()
	}
	sources := make([]string, 0, len(p.Trays))
	for _, t := range p.Trays {
		sources = append(sources, t.ID)
	}
	if len(sources) == 0 {
		sources = []string{"auto", "tray-1", "tray-2", "manual", "bypass"}
	}

	colorModes := []string{"monochrome", "auto"}
	if p.SupportsColor {
		colorModes = []string{"color", "monochrome", "auto"}
	}
	sides := []string{"one-sided"}
	if p.SupportsDuplex {
		sides = []string{"one-sided", "two-sided-long-edge", "two-sided-short-edge"}
	}

	urf := []string{"W8", "SRGB24", "CP1", "RS300-600", "PQ3-4-5"}
	if p.SupportsDuplex {
		urf = append(urf, "DM1")
	}

	displayName := p.Name
	if cfg.AdvertiseSuffix != "" && !strings.Contains(strings.ToLower(displayName), strings.ToLower(strings.TrimSpace(cfg.AdvertiseSuffix))) {
		displayName += cfg.AdvertiseSuffix
	}

	resp := NewResponse(req, StatusOK)
	resp.Groups = append(resp.Groups, Group{
		Tag: TagPrinterAttrs,
		Attributes: []Attribute{
			AttrURI("printer-uri-supported", uri),
			AttrKeyword("uri-security-supported", "none"),
			AttrKeyword("uri-authentication-supported", "none"),
			AttrName("printer-name", displayName),
			AttrText("printer-info", displayName),
			AttrText("printer-location", p.Location),
			AttrText("printer-make-and-model", p.Model),
			AttrURI("printer-uuid", "urn:uuid:"+p.UUID),
			AttrEnum("printer-state", 3), // idle
			AttrKeyword("printer-state-reasons", "none"),
			AttrBool("printer-is-accepting-jobs", p.Enabled),
			AttrInt("queued-job-count", 0),
			AttrKeyword("ipp-versions-supported", "1.1", "2.0"),
			AttrEnum("operations-supported",
				int32(OpPrintJob),
				int32(OpValidateJob),
				int32(OpCreateJob),
				int32(OpSendDocument),
				int32(OpCancelJob),
				int32(OpGetJobAttributes),
				int32(OpGetJobs),
				int32(OpGetPrinterAttributes),
			),
			AttrCharset("charset-configured", "utf-8"),
			AttrCharset("charset-supported", "utf-8"),
			AttrLang("natural-language-configured", "en"),
			AttrLang("generated-natural-language-supported", "en", "de"),
			AttrMime("document-format-default", "application/pdf"),
			AttrMime("document-format-supported", "application/pdf", "image/urf", "image/pwg-raster", "image/jpeg"),
			AttrBool("color-supported", p.SupportsColor),
			AttrKeyword("print-color-mode-default", "auto"),
			AttrKeyword("print-color-mode-supported", colorModes...),
			AttrKeyword("output-mode-default", "auto"),
			AttrKeyword("output-mode-supported", colorModes...),
			AttrKeyword("sides-default", "one-sided"),
			AttrKeyword("sides-supported", sides...),
			AttrInt("copies-default", 1),
			AttrRange("copies-supported", 1, 999),
			AttrInt("number-up-default", 1),
			AttrInt("number-up-supported", 1, 2, 4, 6, 9, 16),
			AttrKeyword("media-default", "iso_a4_210x297mm"),
			AttrKeyword("media-supported", media...),
			AttrKeyword("media-source-default", "auto"),
			AttrKeyword("media-source-supported", sources...),
			AttrEnum("print-quality-default", 4),
			AttrEnum("print-quality-supported", 3, 4, 5),
			AttrResolution("printer-resolution-default", 600, 600, 3),
			{
				Tag:  TagResolution,
				Name: "printer-resolution-supported",
				Values: []Value{
					{Tag: TagResolution, ResX: 300, ResY: 300, Units: 3},
					{Tag: TagResolution, ResX: 600, ResY: 600, Units: 3},
					{Tag: TagResolution, ResX: 1200, ResY: 1200, Units: 3},
				},
			},
			AttrKeyword("urf-supported", urf...),
			AttrKeyword("pwg-raster-document-type-supported", "sgray_8", "srgb_8"),
			AttrInt("pwg-raster-document-resolution-supported", 300, 600, 1200),
		},
	})
	writeIPP(w, resp)
}

func (s *Server) handleCreateJob(w http.ResponseWriter, remoteAddr string, req Message, p config.PrinterConfig) {
	jobName, _ := req.GetString("job-name")
	if jobName == "" {
		jobName = "AirPrint Job"
	}
	user, _ := req.GetString("requesting-user-name")
	opts := extractOptions(req)

	j := s.store.AddJob(jobs.Job{
		PrinterID:   p.ID,
		PrinterName: p.Name,
		Name:        jobName,
		User:        user,
		ClientAddr:  remoteAddr,
		Options:     opts,
		Status:      jobs.StatusPending,
		MaxRetries:  s.store.GetConfig().MaxJobRetries,
	})
	s.metrics.JobsTotal.Add(1)

	s.log.Info("created IPP job (awaiting Send-Document)",
		"job_id", j.ID,
		"printer", p.ID,
		"name", jobName,
		"color_mode", opts.ColorMode,
		"quality", opts.PrintQuality,
		"sides", opts.Sides,
		"media", opts.Media,
		"media_source", opts.MediaSource,
	)

	resp := NewResponse(req, StatusOK)
	resp.Groups = append(resp.Groups, Group{
		Tag: TagJobAttrs,
		Attributes: []Attribute{
			AttrInt("job-id", int32(j.ID)),
			AttrEnum("job-state", 3), // pending
			AttrKeyword("job-state-reasons", "none"),
		},
	})
	writeIPP(w, resp)
}

// handleSendDocument attaches document data to the job created by Create-Job and
// preserves all original job options (color_mode, print_quality, sides, media_source, ...).
func (s *Server) handleSendDocument(w http.ResponseWriter, remoteAddr string, req Message, p config.PrinterConfig) {
	id32, ok := req.GetInt("job-id")
	if !ok || id32 <= 0 {
		// Fallback for non-standard clients that omit job-id.
		s.handlePrintJob(w, remoteAddr, req, p)
		return
	}
	jobRec, found := s.store.GetJob(int(id32))
	if !found {
		writeIPP(w, NewResponse(req, StatusClientNotFound))
		return
	}

	// Merge any explicitly supplied attributes without overwriting Create-Job options with defaults.
	opts := mergeOptions(jobRec.Options, req)
	docFormat, _ := req.GetString("document-format")
	detected := raster.DetectFormat(docFormat, req.Data)
	s.metrics.BytesReceived.Add(int64(len(req.Data)))

	pdfBytes, pageCount, err := convertToPDF(detected, req.Data, opts)
	if err != nil {
		s.failJob(jobRec.ID, err)
		writeIPP(w, NewResponse(req, StatusClientDocFormatNotSupp))
		return
	}

	s.store.UpdateJob(jobRec.ID, func(j *jobs.Job) {
		j.InputFormat = detected
		j.InputBytes = int64(len(req.Data))
		j.Pages = pageCount
		j.Options = opts
		if j.ClientAddr == "" {
			j.ClientAddr = remoteAddr
		}
	})

	if err := s.queue.Enqueue(jobRec.ID, pdfBytes); err != nil {
		s.failJob(jobRec.ID, err)
		writeIPP(w, NewResponse(req, StatusServerInternalError))
		return
	}

	resp := NewResponse(req, StatusOK)
	resp.Groups = append(resp.Groups, Group{
		Tag: TagJobAttrs,
		Attributes: []Attribute{
			AttrInt("job-id", int32(jobRec.ID)),
			AttrEnum("job-state", 5), // processing / queued
			AttrKeyword("job-state-reasons", "job-queued"),
		},
	})
	writeIPP(w, resp)
}

func (s *Server) handlePrintJob(w http.ResponseWriter, remoteAddr string, req Message, p config.PrinterConfig) {
	docFormat, _ := req.GetString("document-format")
	detected := raster.DetectFormat(docFormat, req.Data)
	jobName, _ := req.GetString("job-name")
	if jobName == "" {
		jobName = "AirPrint Job"
	}
	user, _ := req.GetString("requesting-user-name")
	opts := extractOptions(req)

	s.metrics.JobsTotal.Add(1)
	s.metrics.BytesReceived.Add(int64(len(req.Data)))

	jobRec := s.store.AddJob(jobs.Job{
		PrinterID:   p.ID,
		PrinterName: p.Name,
		Name:        jobName,
		User:        user,
		ClientAddr:  remoteAddr,
		InputFormat: detected,
		InputBytes:  int64(len(req.Data)),
		Options:     opts,
		Status:      jobs.StatusPending,
		MaxRetries:  s.store.GetConfig().MaxJobRetries,
	})

	pdfBytes, pageCount, err := convertToPDF(detected, req.Data, opts)
	if err != nil {
		s.failJob(jobRec.ID, err)
		writeIPP(w, NewResponse(req, StatusClientDocFormatNotSupp))
		return
	}

	s.store.UpdateJob(jobRec.ID, func(j *jobs.Job) {
		j.Pages = pageCount
	})

	if err := s.queue.Enqueue(jobRec.ID, pdfBytes); err != nil {
		s.failJob(jobRec.ID, err)
		writeIPP(w, NewResponse(req, StatusServerInternalError))
		return
	}

	resp := NewResponse(req, StatusOK)
	resp.Groups = append(resp.Groups, Group{
		Tag: TagJobAttrs,
		Attributes: []Attribute{
			AttrInt("job-id", int32(jobRec.ID)),
			AttrEnum("job-state", 5), // processing / queued
			AttrKeyword("job-state-reasons", "job-queued"),
		},
	})
	writeIPP(w, resp)
}

func (s *Server) handleGetJobAttributes(w http.ResponseWriter, req Message) {
	id, ok := req.GetInt("job-id")
	if !ok {
		writeIPP(w, NewResponse(req, StatusClientBadRequest))
		return
	}
	j, found := s.store.GetJob(int(id))
	if !found {
		writeIPP(w, NewResponse(req, StatusClientNotFound))
		return
	}
	resp := NewResponse(req, StatusOK)
	resp.Groups = append(resp.Groups, Group{
		Tag:        TagJobAttrs,
		Attributes: jobAttributes(j),
	})
	writeIPP(w, resp)
}

func (s *Server) handleGetJobs(w http.ResponseWriter, req Message, p config.PrinterConfig) {
	list := s.store.ListJobs(p.ID, 50)
	resp := NewResponse(req, StatusOK)
	for _, j := range list {
		resp.Groups = append(resp.Groups, Group{
			Tag:        TagJobAttrs,
			Attributes: jobAttributes(j),
		})
	}
	writeIPP(w, resp)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, req Message) {
	id, ok := req.GetInt("job-id")
	if !ok {
		writeIPP(w, NewResponse(req, StatusClientBadRequest))
		return
	}
	_, found := s.queue.Cancel(int(id))
	if !found {
		writeIPP(w, NewResponse(req, StatusClientNotFound))
		return
	}
	writeIPP(w, NewResponse(req, StatusOK))
}

func (s *Server) failJob(id int, err error) {
	s.metrics.JobsFailed.Add(1)
	s.log.Error("print job failed", "job_id", id, "err", err)
	s.store.UpdateJob(id, func(j *jobs.Job) {
		j.Status = jobs.StatusFailed
		j.Error = err.Error()
		j.CompletedAt = time.Now().UTC()
	})
}

func extractOptions(req Message) jobs.Options {
	opts := jobs.Options{}
	return mergeOptions(opts, req)
}

func mergeOptions(base jobs.Options, req Message) jobs.Options {
	opts := base
	if v, ok := req.GetInt("copies"); ok {
		opts.Copies = int(v)
	}
	if v, ok := req.GetString("print-color-mode"); ok {
		opts.ColorMode = v
	} else if v, ok := req.GetString("output-mode"); ok {
		opts.ColorMode = v
	}
	if v, ok := req.GetString("sides"); ok {
		opts.Sides = v
	}
	if v, ok := req.GetString("media"); ok {
		opts.Media = v
	}
	if v, ok := req.GetString("media-source"); ok {
		opts.MediaSource = v
	}
	if v, ok := req.GetInt("number-up"); ok {
		opts.NumberUp = int(v)
	}
	if v, ok := req.GetInt("print-quality"); ok {
		opts.PrintQuality = int(v)
	}
	opts.Normalize()
	return opts
}

func convertToPDF(format string, data []byte, opts jobs.Options) ([]byte, int, error) {
	switch format {
	case "application/pdf":
		return data, pdf.CountPDFPages(data), nil
	case "image/jpeg":
		w, h, c, err := raster.ParseJPEGDimensions(data)
		if err != nil {
			return nil, 0, err
		}
		return pdf.ImagesToPDF([]raster.PageImage{{
			Width:      w,
			Height:     h,
			DPI:        300,
			Components: c,
			JPEG:       data,
		}}, opts)
	case "image/urf":
		pages, err := raster.DecodeURF(data)
		if err != nil {
			return nil, 0, err
		}
		if opts.ColorMode == "monochrome" {
			toGrayscale(pages)
		}
		return pdf.ImagesToPDF(pages, opts)
	case "image/pwg-raster":
		pages, err := raster.DecodePWG(data)
		if err != nil {
			return nil, 0, err
		}
		if opts.ColorMode == "monochrome" {
			toGrayscale(pages)
		}
		return pdf.ImagesToPDF(pages, opts)
	default:
		return nil, 0, fmt.Errorf("unsupported document format: %s", format)
	}
}

// toGrayscale converts decoded RGB raster pages to luminance-weighted DeviceGray
// so monochrome jobs print strictly in black/gray even if a printer ignores IPP color hints.
func toGrayscale(pages []raster.PageImage) {
	for i := range pages {
		pg := &pages[i]
		if pg.Components != 3 || len(pg.Pixels) < pg.Width*pg.Height*3 {
			continue
		}
		gray := make([]byte, pg.Width*pg.Height)
		for p := 0; p < pg.Width*pg.Height; p++ {
			r := float64(pg.Pixels[p*3])
			g := float64(pg.Pixels[p*3+1])
			b := float64(pg.Pixels[p*3+2])
			y := 0.299*r + 0.587*g + 0.114*b
			if y > 255 {
				y = 255
			}
			gray[p] = byte(y + 0.5)
		}
		pg.Pixels = gray
		pg.Components = 1
	}
}

func jobAttributes(j jobs.Job) []Attribute {
	var state int32 = 3 // pending
	reason := "none"
	switch j.Status {
	case jobs.StatusQueued:
		state = 3
		reason = "job-queued"
	case jobs.StatusProcessing:
		state = 5
		reason = "job-printing"
	case jobs.StatusCompleted:
		state = 9
		reason = "job-completed-successfully"
	case jobs.StatusCanceled:
		state = 7
		reason = "job-canceled-by-user"
	case jobs.StatusFailed:
		state = 8
		reason = "aborted-by-system"
	}
	return []Attribute{
		AttrInt("job-id", int32(j.ID)),
		AttrName("job-name", j.Name),
		AttrName("job-originating-user-name", j.User),
		AttrEnum("job-state", state),
		AttrKeyword("job-state-reasons", reason),
	}
}

func writeIPP(w http.ResponseWriter, msg Message) {
	payload := msg.Encode()
	w.Header().Set("Content-Type", "application/ipp")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}
