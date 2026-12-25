package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/backend"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/discovery"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/mdns"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/metrics"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/pdf"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/queue"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/store"
)

//go:embed static/*
var staticFS embed.FS

// BuildInfo exposes release metadata to the UI/API.
type BuildInfo struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Date    string `json:"date"`
}

// Server serves the embedded Web UI, REST API, health probes, and Prometheus metrics.
type Server struct {
	log        *slog.Logger
	store      *store.Store
	metrics    *metrics.Registry
	scanner    *discovery.Scanner
	advertiser *mdns.Advertiser
	backend    *backend.Client
	queue      *queue.Queue
	build      BuildInfo
	startedAt  time.Time
}

// NewServer constructs the Web UI & API server.
func NewServer(
	log *slog.Logger,
	st *store.Store,
	m *metrics.Registry,
	sc *discovery.Scanner,
	adv *mdns.Advertiser,
	be *backend.Client,
	q *queue.Queue,
	build BuildInfo,
) *Server {
	return &Server{
		log:        log.With("component", "web"),
		store:      st,
		metrics:    m,
		scanner:    sc,
		advertiser: adv,
		backend:    be,
		queue:      q,
		build:      build,
		startedAt:  time.Now().UTC(),
	}
}

// Handler returns the configured HTTP router.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":   "ready",
			"printers": len(s.store.GetConfig().Printers),
		})
	})
	mux.HandleFunc("GET /metrics", s.metrics.Handler())

	// REST API (protected if auth is enabled).
	api := http.NewServeMux()
	api.HandleFunc("GET /api/status", s.handleStatus)
	api.HandleFunc("GET /api/printers", s.handleListPrinters)
	api.HandleFunc("POST /api/printers", s.handleUpsertPrinter)
	api.HandleFunc("DELETE /api/printers/{id}", s.handleDeletePrinter)
	api.HandleFunc("POST /api/discovery/scan", s.handleScan)
	api.HandleFunc("POST /api/testprint", s.handleTestPrint)
	api.HandleFunc("GET /api/jobs", s.handleListJobs)
	api.HandleFunc("DELETE /api/jobs", s.handleClearJobs)
	api.HandleFunc("POST /api/jobs/{id}/retry", s.handleRetryJob)
	api.HandleFunc("POST /api/jobs/{id}/cancel", s.handleCancelJob)
	api.HandleFunc("GET /api/config", s.handleGetConfig)
	api.HandleFunc("PUT /api/config", s.handleUpdateConfig)

	sub, _ := fs.Sub(staticFS, "static")
	fileServer := http.FileServer(http.FS(sub))

	protected := s.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			api.ServeHTTP(w, r)
			return
		}
		fileServer.ServeHTTP(w, r)
	}))

	mux.Handle("/api/", protected)
	mux.Handle("/", protected)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := s.store.GetConfig()
		switch r.URL.Path {
		case "/healthz", "/readyz":
			if cfg.PublicHealthNoAuth {
				mux.ServeHTTP(w, r)
				return
			}
		case "/metrics":
			if cfg.PublicMetricsNoAuth {
				mux.ServeHTTP(w, r)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := s.store.GetConfig().Auth
		if !auth.Enabled {
			next.ServeHTTP(w, r)
			return
		}

		if auth.Token != "" {
			if tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); tok != "" && tok != r.Header.Get("Authorization") {
				if subtle.ConstantTimeCompare([]byte(tok), []byte(auth.Token)) == 1 {
					next.ServeHTTP(w, r)
					return
				}
			}
			if tok := r.Header.Get("X-API-Token"); tok != "" {
				if subtle.ConstantTimeCompare([]byte(tok), []byte(auth.Token)) == 1 {
					next.ServeHTTP(w, r)
					return
				}
			}
		}

		if auth.Username != "" && auth.Password != "" {
			u, p, ok := r.BasicAuth()
			if ok &&
				subtle.ConstantTimeCompare([]byte(u), []byte(auth.Username)) == 1 &&
				subtle.ConstantTimeCompare([]byte(p), []byte(auth.Password)) == 1 {
				next.ServeHTTP(w, r)
				return
			}
		}

		w.Header().Set("WWW-Authenticate", `Basic realm="lexmark-airprint-bridge"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	cfg := s.store.GetConfig()
	allJobs := s.store.ListJobs("", 1000)
	var completed, failed int
	for _, j := range allJobs {
		switch j.Status {
		case jobs.StatusCompleted:
			completed++
		case jobs.StatusFailed:
			failed++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"build":        s.build,
		"uptime_sec":   int64(time.Since(s.startedAt).Seconds()),
		"ipp_port":     cfg.IPPPort,
		"http_port":    cfg.HTTPPort,
		"auth_enabled": cfg.Auth.Enabled,
		"printers":     len(cfg.Printers),
		"jobs_total":   len(allJobs),
		"jobs_ok":      completed,
		"jobs_failed":  failed,
		"queue_depth":  s.queue.Depth(),
		"spool_bytes":  s.queue.SpoolBytes(),
		"workers":      cfg.WorkerConcurrency,
		"last_scan":    s.scanner.LastScan(),
		"scanning":     s.scanner.IsScanning(),
	})
}

type printerView struct {
	config.PrinterConfig
	SNMP *discovery.SNMPInfo `json:"snmp,omitempty"`
}

func (s *Server) handleListPrinters(w http.ResponseWriter, _ *http.Request) {
	cfg := s.store.GetConfig()
	out := make([]printerView, 0, len(cfg.Printers))
	for _, p := range cfg.Printers {
		pv := printerView{PrinterConfig: p}
		if info, ok := s.scanner.Status(p.Host); ok {
			cp := info
			pv.SNMP = &cp
		}
		out = append(out, pv)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpsertPrinter(w http.ResponseWriter, r *http.Request) {
	var p config.PrinterConfig
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ungültiges JSON: " + err.Error()})
		return
	}
	if strings.TrimSpace(p.Host) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Host/IP ist erforderlich"})
		return
	}
	p.Manual = true
	if p.Name == "" {
		p.Name = p.Model
	}
	if p.Name == "" {
		p.Name = "Lexmark " + p.Host
	}
	if p.Model == "" {
		p.Model = "Lexmark CX517de"
	}
	if p.DiscoverySource == "" {
		p.DiscoverySource = "manual"
	}
	saved, err := s.store.UpsertPrinter(p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.metrics.PrintersGauge.Store(int64(len(s.store.GetConfig().Printers)))
	if s.advertiser != nil {
		go s.advertiser.AnnounceAll(120)
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeletePrinter(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeletePrinter(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Drucker nicht gefunden"})
		return
	}
	s.metrics.PrintersGauge.Store(int64(len(s.store.GetConfig().Printers)))
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	found, err := s.scanner.ScanNow(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if s.advertiser != nil {
		go s.advertiser.AnnounceAll(120)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"found": found,
		"count": len(found),
	})
}

func (s *Server) handleTestPrint(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrinterID string       `json:"printer_id"`
		Options   jobs.Options `json:"options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ungültiges JSON"})
		return
	}
	p, ok := s.store.GetPrinter(req.PrinterID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Drucker nicht gefunden"})
		return
	}
	req.Options.Normalize()
	pdfData := pdf.GenerateTestPage(p.Name, p.Host, req.Options)

	s.metrics.JobsTotal.Add(1)
	jobRec := s.store.AddJob(jobs.Job{
		PrinterID:    p.ID,
		PrinterName:  p.Name,
		Name:         "Web-UI Testdruck",
		User:         "web-ui",
		ClientAddr:   r.RemoteAddr,
		InputFormat:  "application/pdf",
		OutputFormat: "application/pdf",
		InputBytes:   int64(len(pdfData)),
		OutputBytes:  int64(len(pdfData)),
		Pages:        1,
		Options:      req.Options,
		Status:       jobs.StatusPending,
		IsTestPrint:  true,
		MaxRetries:   s.store.GetConfig().MaxJobRetries,
	})

	if err := s.queue.Enqueue(jobRec.ID, pdfData); err != nil {
		s.metrics.JobsFailed.Add(1)
		updated, _ := s.store.UpdateJob(jobRec.ID, func(j *jobs.Job) {
			j.Status = jobs.StatusFailed
			j.Error = err.Error()
			j.CompletedAt = time.Now().UTC()
		})
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "job": updated})
		return
	}
	updated, _ := s.store.GetJob(jobRec.ID)
	writeJSON(w, http.StatusAccepted, updated)
}

func (s *Server) handleRetryJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ungültige Job-ID"})
		return
	}
	updated, err := s.queue.Retry(id)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ungültige Job-ID"})
		return
	}
	updated, found := s.queue.Cancel(id)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Job nicht gefunden"})
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	printerID := r.URL.Query().Get("printer_id")
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	writeJSON(w, http.StatusOK, s.store.ListJobs(printerID, limit))
}

func (s *Server) handleClearJobs(w http.ResponseWriter, _ *http.Request) {
	if err := s.store.ClearJobs(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cleared"})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.store.GetConfig().Redacted())
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var patch struct {
		AdvertiseHost      *string                 `json:"advertise_host"`
		AdvertiseSuffix    *string                 `json:"advertise_suffix"`
		AdvertiseAirPrint  *bool                   `json:"advertise_airprint"`
		LogLevel           *string                 `json:"log_level"`
		MaxJobHistory      *int                    `json:"max_job_history"`
		WorkerConcurrency  *int                    `json:"worker_concurrency"`
		MaxJobRetries      *int                    `json:"max_job_retries"`
		MaxUploadMB        *int                    `json:"max_upload_mb"`
		DefaultBackendMode *config.BackendMode     `json:"default_backend_mode"`
		DefaultFallbackRAW *bool                   `json:"default_fallback_raw"`
		Discovery          *config.DiscoveryConfig `json:"discovery"`
		Auth               *config.AuthConfig      `json:"auth"`
	}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ungültiges JSON: " + err.Error()})
		return
	}
	updated, err := s.store.UpdateConfig(func(cfg *config.Config) error {
		if patch.AdvertiseHost != nil {
			cfg.AdvertiseHost = strings.TrimSpace(*patch.AdvertiseHost)
		}
		if patch.AdvertiseSuffix != nil {
			cfg.AdvertiseSuffix = *patch.AdvertiseSuffix
		}
		if patch.AdvertiseAirPrint != nil {
			cfg.AdvertiseAirPrint = *patch.AdvertiseAirPrint
		}
		if patch.LogLevel != nil {
			cfg.LogLevel = strings.ToLower(strings.TrimSpace(*patch.LogLevel))
		}
		if patch.MaxJobHistory != nil && *patch.MaxJobHistory > 0 {
			cfg.MaxJobHistory = *patch.MaxJobHistory
		}
		if patch.WorkerConcurrency != nil && *patch.WorkerConcurrency > 0 && *patch.WorkerConcurrency <= 16 {
			cfg.WorkerConcurrency = *patch.WorkerConcurrency
		}
		if patch.MaxJobRetries != nil && *patch.MaxJobRetries >= 0 && *patch.MaxJobRetries <= 10 {
			cfg.MaxJobRetries = *patch.MaxJobRetries
		}
		if patch.MaxUploadMB != nil && *patch.MaxUploadMB > 0 && *patch.MaxUploadMB <= 1024 {
			cfg.MaxUploadMB = *patch.MaxUploadMB
		}
		if patch.DefaultBackendMode != nil && (*patch.DefaultBackendMode == config.BackendIPP || *patch.DefaultBackendMode == config.BackendRAW) {
			cfg.DefaultBackendMode = *patch.DefaultBackendMode
		}
		if patch.DefaultFallbackRAW != nil {
			cfg.DefaultFallbackRAW = *patch.DefaultFallbackRAW
		}
		if patch.Discovery != nil {
			cfg.Discovery = *patch.Discovery
		}
		if patch.Auth != nil {
			// Keep existing password/token when UI sends masked placeholder.
			if patch.Auth.Password == "********" {
				patch.Auth.Password = cfg.Auth.Password
			}
			if patch.Auth.Token == "********" {
				patch.Auth.Token = cfg.Auth.Token
			}
			cfg.Auth = *patch.Auth
		}
		return nil
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if s.advertiser != nil {
		go s.advertiser.AnnounceAll(120)
	}
	writeJSON(w, http.StatusOK, updated.Redacted())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
