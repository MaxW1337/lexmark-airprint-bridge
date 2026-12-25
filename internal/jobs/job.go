package jobs

import "time"

// Status represents the lifecycle state of a print job.
type Status string

const (
	StatusPending    Status = "pending"
	StatusQueued     Status = "queued"
	StatusProcessing Status = "processing"
	StatusCompleted  Status = "completed"
	StatusFailed     Status = "failed"
	StatusCanceled   Status = "canceled"
)

// Options holds normalized print job parameters extracted from IPP or the Web UI.
type Options struct {
	Copies       int    `json:"copies"`
	ColorMode    string `json:"color_mode"`   // color, monochrome, auto
	Sides        string `json:"sides"`        // one-sided, two-sided-long-edge, two-sided-short-edge
	Media        string `json:"media"`        // iso_a4_210x297mm, na_letter_8.5x11in, ...
	MediaSource  string `json:"media_source"` // auto, tray-1, tray-2, manual, bypass
	NumberUp     int    `json:"number_up"`    // 1, 2, 4, 6, 9, 16
	PrintQuality int    `json:"print_quality"`
}

// Normalize ensures job options contain valid defaults.
func (o *Options) Normalize() {
	if o.Copies <= 0 {
		o.Copies = 1
	}
	if o.Copies > 999 {
		o.Copies = 999
	}
	switch o.ColorMode {
	case "color", "monochrome", "auto":
	default:
		o.ColorMode = "auto"
	}
	switch o.Sides {
	case "one-sided", "two-sided-long-edge", "two-sided-short-edge":
	default:
		o.Sides = "one-sided"
	}
	if o.Media == "" {
		o.Media = "iso_a4_210x297mm"
	}
	if o.MediaSource == "" {
		o.MediaSource = "auto"
	}
	switch o.NumberUp {
	case 1, 2, 4, 6, 9, 16:
	default:
		o.NumberUp = 1
	}
	if o.PrintQuality < 3 || o.PrintQuality > 5 {
		o.PrintQuality = 4
	}
}

// Job captures metadata and outcome for a single print job.
type Job struct {
	ID            int       `json:"id"`
	PrinterID     string    `json:"printer_id"`
	PrinterName   string    `json:"printer_name"`
	Name          string    `json:"name"`
	User          string    `json:"user,omitempty"`
	ClientAddr    string    `json:"client_addr,omitempty"`
	InputFormat   string    `json:"input_format"`
	OutputFormat  string    `json:"output_format"`
	BackendUsed   string    `json:"backend_used,omitempty"`
	UsedFallback  bool      `json:"used_fallback,omitempty"`
	InputBytes    int64     `json:"input_bytes"`
	OutputBytes   int64     `json:"output_bytes"`
	Pages         int       `json:"pages"`
	Options       Options   `json:"options"`
	Status        Status    `json:"status"`
	Error         string    `json:"error,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	CompletedAt   time.Time `json:"completed_at,omitempty"`
	DurationMs    int64     `json:"duration_ms,omitempty"`
	IsTestPrint   bool      `json:"is_test_print,omitempty"`
	RemoteJobID   int       `json:"remote_job_id,omitempty"`
	RemoteMessage string    `json:"remote_message,omitempty"`
	Attempts      int       `json:"attempts,omitempty"`
	MaxRetries    int       `json:"max_retries,omitempty"`
	SpoolFile     string    `json:"spool_file,omitempty"`
}
