package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// BackendMode defines how print jobs are delivered to the target printer.
type BackendMode string

const (
	BackendIPP BackendMode = "ipp"
	BackendRAW BackendMode = "raw"
)

// TrayConfig maps an AirPrint media-source name to a printer-specific tray identifier/label.
type TrayConfig struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	MediaSize   string `json:"media_size,omitempty"`
	PJLSource   string `json:"pjl_source,omitempty"`
	IPPSource   string `json:"ipp_source,omitempty"`
	IsDefault   bool   `json:"is_default,omitempty"`
	Description string `json:"description,omitempty"`
}

// PrinterConfig represents a managed printer (either auto-discovered or manually configured).
type PrinterConfig struct {
	ID              string       `json:"id"`
	UUID            string       `json:"uuid"`
	Name            string       `json:"name"`
	Model           string       `json:"model"`
	Location        string       `json:"location,omitempty"`
	Host            string       `json:"host"`
	IPPPort         int          `json:"ipp_port"`
	IPPPath         string       `json:"ipp_path"`
	RAWPort         int          `json:"raw_port"`
	BackendMode     BackendMode  `json:"backend_mode"`
	FallbackToRAW   bool         `json:"fallback_to_raw"`
	Enabled         bool         `json:"enabled"`
	Manual          bool         `json:"manual"`
	SupportsColor   bool         `json:"supports_color"`
	SupportsDuplex  bool         `json:"supports_duplex"`
	SNMPCommunity   string       `json:"snmp_community,omitempty"`
	SNMPPort        int          `json:"snmp_port,omitempty"`
	MediaSupported  []string     `json:"media_supported,omitempty"`
	Trays           []TrayConfig `json:"trays,omitempty"`
	LastSeen        time.Time    `json:"last_seen,omitempty"`
	DiscoverySource string       `json:"discovery_source,omitempty"`
}

// AuthConfig controls optional Web UI / REST API authentication.
type AuthConfig struct {
	Enabled  bool   `json:"enabled"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Token    string `json:"token,omitempty"`
}

// DiscoveryConfig controls automatic LAN printer discovery.
type DiscoveryConfig struct {
	Enabled       bool     `json:"enabled"`
	Interval      string   `json:"interval"`
	MDNSEnabled   bool     `json:"mdns_enabled"`
	SNMPEnabled   bool     `json:"snmp_enabled"`
	SNMPSubnet    string   `json:"snmp_subnet,omitempty"`
	SNMPCommunity string   `json:"snmp_community"`
	SNMPPort      int      `json:"snmp_port"`
	FilterVendors []string `json:"filter_vendors,omitempty"`
}

// Config is the root configuration persisted under DATA_DIR/config.json.
type Config struct {
	DataDir             string          `json:"data_dir"`
	HTTPPort            int             `json:"http_port"`
	IPPPort             int             `json:"ipp_port"`
	AdvertiseHost       string          `json:"advertise_host,omitempty"`
	LogLevel            string          `json:"log_level"`
	LogFormat           string          `json:"log_format"`
	MaxJobHistory       int             `json:"max_job_history"`
	WorkerConcurrency   int             `json:"worker_concurrency"`
	MaxJobRetries       int             `json:"max_job_retries"`
	MaxUploadMB         int             `json:"max_upload_mb"`
	AdvertiseSuffix     string          `json:"advertise_suffix"`
	DefaultBackendMode  BackendMode     `json:"default_backend_mode"`
	DefaultFallbackRAW  bool            `json:"default_fallback_raw"`
	Auth                AuthConfig      `json:"auth"`
	Discovery           DiscoveryConfig `json:"discovery"`
	Printers            []PrinterConfig `json:"printers"`
	AdvertiseAirPrint   bool            `json:"advertise_airprint"`
	PublicHealthNoAuth  bool            `json:"public_health_no_auth"`
	PublicMetricsNoAuth bool            `json:"public_metrics_no_auth"`
}

// DefaultTrays returns standard tray mappings suitable for the Lexmark CX517de.
func DefaultTrays() []TrayConfig {
	return []TrayConfig{
		{ID: "auto", Label: "Automatik", IPPSource: "auto", PJLSource: "AUTO", IsDefault: true},
		{ID: "tray-1", Label: "Fach 1 (250 Blatt)", MediaSize: "iso_a4_210x297mm", IPPSource: "tray-1", PJLSource: "TRAY1"},
		{ID: "tray-2", Label: "Fach 2 (Optional 550 Blatt)", MediaSize: "iso_a4_210x297mm", IPPSource: "tray-2", PJLSource: "TRAY2"},
		{ID: "manual", Label: "Mehrzweckzuführung / Manuell", IPPSource: "manual", PJLSource: "MANUAL"},
		{ID: "bypass", Label: "Bypass / Einzelblatt", IPPSource: "by-pass-tray", PJLSource: "MPFEEDER"},
	}
}

// DefaultMedia returns the standard supported media sizes.
func DefaultMedia() []string {
	return []string{
		"iso_a4_210x297mm",
		"iso_a5_148x210mm",
		"iso_a6_105x148mm",
		"iso_b5_176x250mm",
		"na_letter_8.5x11in",
		"na_legal_8.5x14in",
		"na_executive_7.25x10.5in",
		"iso_dl_110x220mm",
	}
}

// Default returns a baseline configuration with safe non-root defaults.
func Default() Config {
	return Config{
		DataDir:             "/data",
		HTTPPort:            8080,
		IPPPort:             8631,
		LogLevel:            "info",
		LogFormat:           "json",
		MaxJobHistory:       500,
		WorkerConcurrency:   2,
		MaxJobRetries:       2,
		MaxUploadMB:         128,
		AdvertiseSuffix:     " (AirPrint)",
		DefaultBackendMode:  BackendIPP,
		DefaultFallbackRAW:  true,
		AdvertiseAirPrint:   true,
		PublicHealthNoAuth:  true,
		PublicMetricsNoAuth: true,
		Discovery: DiscoveryConfig{
			Enabled:       true,
			Interval:      "5m",
			MDNSEnabled:   true,
			SNMPEnabled:   true,
			SNMPCommunity: "public",
			SNMPPort:      161,
			FilterVendors: []string{"lexmark"},
		},
		Printers: []PrinterConfig{},
	}
}

// ApplyEnv overrides configuration values from environment variables.
func (c *Config) ApplyEnv() {
	if v := strings.TrimSpace(os.Getenv("DATA_DIR")); v != "" {
		c.DataDir = v
	}
	if v, ok := envInt("HTTP_PORT"); ok {
		c.HTTPPort = v
	}
	if v, ok := envInt("IPP_PORT"); ok {
		c.IPPPort = v
	}
	if v := strings.TrimSpace(os.Getenv("ADVERTISE_HOST")); v != "" {
		c.AdvertiseHost = v
	}
	if v := strings.TrimSpace(os.Getenv("LOG_LEVEL")); v != "" {
		c.LogLevel = strings.ToLower(v)
	}
	if v := strings.TrimSpace(os.Getenv("LOG_FORMAT")); v != "" {
		c.LogFormat = strings.ToLower(v)
	}
	if v, ok := envInt("MAX_JOB_HISTORY"); ok && v > 0 {
		c.MaxJobHistory = v
	}
	if v, ok := envInt("WORKER_CONCURRENCY"); ok && v > 0 {
		c.WorkerConcurrency = v
	}
	if v, ok := envInt("MAX_JOB_RETRIES"); ok && v >= 0 {
		c.MaxJobRetries = v
	}
	if v, ok := envInt("MAX_UPLOAD_MB"); ok && v > 0 {
		c.MaxUploadMB = v
	}
	if v := os.Getenv("ADVERTISE_SUFFIX"); v != "" {
		c.AdvertiseSuffix = v
	}
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("BACKEND_MODE"))); v == string(BackendIPP) || v == string(BackendRAW) {
		c.DefaultBackendMode = BackendMode(v)
	}
	if v, ok := envBool("FALLBACK_TO_RAW"); ok {
		c.DefaultFallbackRAW = v
	}
	if v, ok := envBool("ADVERTISE_AIRPRINT"); ok {
		c.AdvertiseAirPrint = v
	}
	if v, ok := envBool("DISCOVERY_ENABLED"); ok {
		c.Discovery.Enabled = v
	}
	if v := strings.TrimSpace(os.Getenv("DISCOVERY_INTERVAL")); v != "" {
		c.Discovery.Interval = v
	}
	if v, ok := envBool("MDNS_DISCOVERY_ENABLED"); ok {
		c.Discovery.MDNSEnabled = v
	}
	if v, ok := envBool("SNMP_DISCOVERY_ENABLED"); ok {
		c.Discovery.SNMPEnabled = v
	}
	if v := strings.TrimSpace(os.Getenv("SNMP_SUBNET")); v != "" {
		c.Discovery.SNMPSubnet = v
	}
	if v := strings.TrimSpace(os.Getenv("SNMP_COMMUNITY")); v != "" {
		c.Discovery.SNMPCommunity = v
	}
	if v, ok := envInt("SNMP_PORT"); ok && v > 0 {
		c.Discovery.SNMPPort = v
	}
	if user := strings.TrimSpace(os.Getenv("AUTH_USER")); user != "" {
		c.Auth.Username = user
	}
	if pass := os.Getenv("AUTH_PASSWORD"); pass != "" {
		c.Auth.Password = pass
	}
	if tok := strings.TrimSpace(os.Getenv("AUTH_TOKEN")); tok != "" {
		c.Auth.Token = tok
	}
	if c.Auth.Token != "" || (c.Auth.Username != "" && c.Auth.Password != "") {
		c.Auth.Enabled = true
	}
}

// ParseDiscoveryInterval returns a validated scan interval duration.
func (c Config) ParseDiscoveryInterval() time.Duration {
	d, err := time.ParseDuration(c.Discovery.Interval)
	if err != nil || d < 15*time.Second {
		return 5 * time.Minute
	}
	return d
}

// EnsureDefaults fills missing fields on printers and top-level settings.
func (c *Config) EnsureDefaults() {
	if c.HTTPPort <= 0 {
		c.HTTPPort = 8080
	}
	if c.IPPPort <= 0 {
		c.IPPPort = 8631
	}
	if c.MaxJobHistory <= 0 {
		c.MaxJobHistory = 500
	}
	if c.WorkerConcurrency <= 0 {
		c.WorkerConcurrency = 2
	}
	if c.MaxJobRetries < 0 {
		c.MaxJobRetries = 0
	}
	if c.MaxUploadMB <= 0 {
		c.MaxUploadMB = 128
	}
	if c.AdvertiseSuffix == "" {
		c.AdvertiseSuffix = " (AirPrint)"
	}
	if c.DefaultBackendMode == "" {
		c.DefaultBackendMode = BackendIPP
	}
	if c.Discovery.SNMPCommunity == "" {
		c.Discovery.SNMPCommunity = "public"
	}
	if c.Discovery.SNMPPort <= 0 {
		c.Discovery.SNMPPort = 161
	}
	if c.Discovery.Interval == "" {
		c.Discovery.Interval = "5m"
	}
	for i := range c.Printers {
		p := &c.Printers[i]
		if p.ID == "" {
			p.ID = Slugify(p.Name)
			if p.ID == "" {
				p.ID = fmt.Sprintf("printer-%d", i+1)
			}
		}
		if p.UUID == "" {
			p.UUID = NewUUID()
		}
		if p.IPPPort <= 0 {
			p.IPPPort = 631
		}
		if p.IPPPath == "" {
			p.IPPPath = "/ipp/print"
		}
		if !strings.HasPrefix(p.IPPPath, "/") {
			p.IPPPath = "/" + p.IPPPath
		}
		if p.RAWPort <= 0 {
			p.RAWPort = 9100
		}
		if p.BackendMode == "" {
			p.BackendMode = c.DefaultBackendMode
		}
		if p.SNMPPort <= 0 {
			p.SNMPPort = c.Discovery.SNMPPort
		}
		if p.SNMPCommunity == "" {
			p.SNMPCommunity = c.Discovery.SNMPCommunity
		}
		if len(p.MediaSupported) == 0 {
			p.MediaSupported = DefaultMedia()
		}
		if len(p.Trays) == 0 {
			p.Trays = DefaultTrays()
		}
	}
}

// Redacted returns a copy of the config safe to expose over the Web API.
func (c Config) Redacted() Config {
	out := c
	if out.Auth.Password != "" {
		out.Auth.Password = "********"
	}
	if out.Auth.Token != "" {
		out.Auth.Token = "********"
	}
	return out
}

// NewUUID generates a random RFC 4122 v4 UUID string without external dependencies.
func NewUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(b[0:4]),
		hex.EncodeToString(b[4:6]),
		hex.EncodeToString(b[6:8]),
		hex.EncodeToString(b[8:10]),
		hex.EncodeToString(b[10:16]),
	)
}

// Slugify converts a printer name into a URL-safe identifier.
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case !prevDash && b.Len() > 0:
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func envInt(key string) (int, bool) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, false
	}
	return n, true
}

func envBool(key string) (bool, bool) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return false, false
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, false
	}
	return b, true
}
