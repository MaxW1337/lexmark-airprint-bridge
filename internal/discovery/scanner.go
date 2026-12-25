package discovery

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/mdns"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/metrics"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/store"
)

// DiscoveredPrinter holds live discovery & SNMP telemetry for the UI.
type DiscoveredPrinter struct {
	Host     string    `json:"host"`
	Name     string    `json:"name"`
	Model    string    `json:"model"`
	IPPPort  int       `json:"ipp_port"`
	IPPPath  string    `json:"ipp_path"`
	Source   string    `json:"source"` // mdns, snmp, mdns+snmp
	LastSeen time.Time `json:"last_seen"`
	SNMP     *SNMPInfo `json:"snmp,omitempty"`
	Color    bool      `json:"color"`
	Duplex   bool      `json:"duplex"`
}

// Scanner performs periodic mDNS & SNMP discovery of Lexmark printers in the LAN.
type Scanner struct {
	log     *slog.Logger
	store   *store.Store
	metrics *metrics.Registry

	mu       sync.RWMutex
	lastScan time.Time
	status   map[string]SNMPInfo // keyed by printer host
	found    []DiscoveredPrinter
	scanning bool
}

// NewScanner creates a new LAN printer discovery scanner.
func NewScanner(log *slog.Logger, st *store.Store, m *metrics.Registry) *Scanner {
	return &Scanner{
		log:     log.With("component", "discovery"),
		store:   st,
		metrics: m,
		status:  map[string]SNMPInfo{},
	}
}

// Run executes an initial scan and then repeats at the configured interval.
func (s *Scanner) Run(ctx context.Context) {
	cfg := s.store.GetConfig()
	if cfg.Discovery.Enabled {
		_, _ = s.ScanNow(ctx)
	}
	for {
		interval := s.store.GetConfig().ParseDiscoveryInterval()
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			if s.store.GetConfig().Discovery.Enabled {
				_, _ = s.ScanNow(ctx)
			}
		}
	}
}

// Status returns the last SNMP telemetry snapshot for a given host.
func (s *Scanner) Status(host string) (SNMPInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	info, ok := s.status[host]
	return info, ok
}

// LastScan returns the timestamp of the last completed discovery run.
func (s *Scanner) LastScan() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastScan
}

// IsScanning reports whether a scan is currently running.
func (s *Scanner) IsScanning() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.scanning
}

// ScanNow runs an immediate mDNS + SNMP discovery cycle and refreshes telemetry for configured printers.
func (s *Scanner) ScanNow(ctx context.Context) ([]DiscoveredPrinter, error) {
	s.mu.Lock()
	if s.scanning {
		cur := append([]DiscoveredPrinter(nil), s.found...)
		s.mu.Unlock()
		return cur, nil
	}
	s.scanning = true
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.scanning = false
		s.lastScan = time.Now().UTC()
		s.mu.Unlock()
	}()

	s.metrics.DiscoveryRuns.Add(1)
	cfg := s.store.GetConfig()
	foundMap := map[string]*DiscoveredPrinter{}

	if cfg.Discovery.MDNSEnabled {
		mdnsHits, err := browseMDNS(ctx, 2*time.Second)
		if err != nil {
			s.log.Warn("mDNS discovery error", "err", err)
			s.metrics.DiscoveryErrors.Add(1)
		}
		for _, h := range mdnsHits {
			if !matchesVendor(cfg.Discovery.FilterVendors, h.Name, h.Model) {
				continue
			}
			cp := h
			foundMap[h.Host] = &cp
		}
	}

	// Poll SNMP for already discovered hosts and configured printers.
	if cfg.Discovery.SNMPEnabled {
		for _, p := range cfg.Printers {
			if p.Host == "" {
				continue
			}
			if info, err := QuerySNMP(ctx, p.Host, p.SNMPPort, p.SNMPCommunity, 1500*time.Millisecond); err == nil {
				s.mu.Lock()
				s.status[p.Host] = info
				s.mu.Unlock()
				if dp, ok := foundMap[p.Host]; ok {
					dp.SNMP = &info
					dp.Source = "mdns+snmp"
					if dp.Model == "" {
						dp.Model = info.Model
					}
				}
			}
		}

		if cfg.Discovery.SNMPSubnet != "" {
			for _, ip := range expandCIDR(cfg.Discovery.SNMPSubnet, 256) {
				if ctx.Err() != nil {
					break
				}
				if _, exists := foundMap[ip]; exists {
					continue
				}
				info, err := QuerySNMP(ctx, ip, cfg.Discovery.SNMPPort, cfg.Discovery.SNMPCommunity, 400*time.Millisecond)
				if err != nil {
					continue
				}
				if !matchesVendor(cfg.Discovery.FilterVendors, info.SysDescr, info.Model) {
					continue
				}
				s.mu.Lock()
				s.status[ip] = info
				s.mu.Unlock()
				name := info.Model
				if name == "" {
					name = "Lexmark " + ip
				}
				foundMap[ip] = &DiscoveredPrinter{
					Host:     ip,
					Name:     name,
					Model:    info.Model,
					IPPPort:  631,
					IPPPath:  "/ipp/print",
					Source:   "snmp",
					LastSeen: time.Now().UTC(),
					SNMP:     &info,
					Color:    true,
					Duplex:   true,
				}
			}
		}
	}

	results := make([]DiscoveredPrinter, 0, len(foundMap))
	for _, dp := range foundMap {
		results = append(results, *dp)
		p := config.PrinterConfig{
			Name:            dp.Name,
			Model:           dp.Model,
			Host:            dp.Host,
			IPPPort:         dp.IPPPort,
			IPPPath:         dp.IPPPath,
			RAWPort:         9100,
			BackendMode:     cfg.DefaultBackendMode,
			FallbackToRAW:   cfg.DefaultFallbackRAW,
			Enabled:         true,
			Manual:          false,
			SupportsColor:   dp.Color,
			SupportsDuplex:  dp.Duplex,
			SNMPCommunity:   cfg.Discovery.SNMPCommunity,
			SNMPPort:        cfg.Discovery.SNMPPort,
			LastSeen:        dp.LastSeen,
			DiscoverySource: dp.Source,
		}
		if _, err := s.store.UpsertPrinter(p); err != nil {
			s.log.Warn("failed to persist discovered printer", "host", dp.Host, "err", err)
		}
	}

	s.metrics.PrintersGauge.Store(int64(len(s.store.GetConfig().Printers)))
	s.mu.Lock()
	s.found = results
	s.mu.Unlock()
	return results, nil
}

func browseMDNS(ctx context.Context, wait time.Duration) ([]DiscoveredPrinter, error) {
	addr, err := net.ResolveUDPAddr("udp4", mdns.MDNSGroup)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	query := mdns.Message{
		Questions: []mdns.Question{
			{Name: "_ipp._tcp.local.", Type: mdns.TypePTR, Class: mdns.ClassQU},
			{Name: "_printer._tcp.local.", Type: mdns.TypePTR, Class: mdns.ClassQU},
		},
	}.Encode()
	if _, err := conn.WriteToUDP(query, addr); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(wait)
	type svcEntry struct {
		name   string
		target string
		port   int
		txt    map[string]string
	}
	services := map[string]*svcEntry{}
	hosts := map[string]string{} // hostname -> IPv4

	buf := make([]byte, 9000)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			break
		}
		_ = conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		msg, err := mdns.ParseMessage(buf[:n])
		if err != nil {
			continue
		}
		all := append(msg.Answers, msg.Additional...)
		for _, rr := range all {
			switch rr.Type {
			case mdns.TypeSRV:
				e := services[rr.Name]
				if e == nil {
					e = &svcEntry{name: strings.Split(rr.Name, "._")[0]}
					services[rr.Name] = e
				}
				e.target = strings.TrimSuffix(rr.Target, ".")
				e.port = int(rr.Port)
			case mdns.TypeTXT:
				e := services[rr.Name]
				if e == nil {
					e = &svcEntry{name: strings.Split(rr.Name, "._")[0]}
					services[rr.Name] = e
				}
				e.txt = mdns.ParseTXTMap(rr.TXT)
			case mdns.TypeA:
				if ip4 := rr.IP.To4(); ip4 != nil {
					hosts[strings.TrimSuffix(rr.Name, ".")] = ip4.String()
				}
			}
		}
	}

	var out []DiscoveredPrinter
	byHost := map[string]DiscoveredPrinter{}
	now := time.Now().UTC()
	for _, e := range services {
		ip := hosts[e.target]
		if ip == "" {
			continue
		}
		// Skip our own bridge announcements.
		lowerName := strings.ToLower(e.name)
		if strings.Contains(lowerName, "airprint bridge") || strings.Contains(lowerName, "(airprint)") {
			continue
		}
		isIPP := e.port != 515
		port := e.port
		if port <= 0 || port == 515 {
			port = 631
		}
		rp := "/ipp/print"
		model := e.name
		color := true
		duplex := true
		if e.txt != nil {
			if v := e.txt["rp"]; v != "" {
				rp = "/" + strings.TrimPrefix(v, "/")
			}
			if v := e.txt["ty"]; v != "" {
				model = v
			}
			if strings.EqualFold(e.txt["color"], "F") {
				color = false
			}
			if strings.EqualFold(e.txt["duplex"], "F") {
				duplex = false
			}
		}
		// Prefer _ipp._tcp entries (port 631) over _printer._tcp (LPD port 515).
		if existing, exists := byHost[ip]; exists && existing.IPPPort == 631 && !isIPP {
			continue
		}
		byHost[ip] = DiscoveredPrinter{
			Host:     ip,
			Name:     e.name,
			Model:    model,
			IPPPort:  port,
			IPPPath:  rp,
			Source:   "mdns",
			LastSeen: now,
			Color:    color,
			Duplex:   duplex,
		}
	}
	for _, dp := range byHost {
		out = append(out, dp)
	}
	return out, nil
}

func matchesVendor(filters []string, fields ...string) bool {
	if len(filters) == 0 {
		return true
	}
	joined := strings.ToLower(strings.Join(fields, " "))
	for _, f := range filters {
		f = strings.ToLower(strings.TrimSpace(f))
		if f == "" || f == "*" || strings.Contains(joined, f) {
			return true
		}
	}
	return false
}

func expandCIDR(cidr string, maxHosts int) []string {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil || !prefix.Addr().Is4() {
		return nil
	}
	prefix = prefix.Masked()
	var ips []string
	for addr := prefix.Addr(); prefix.Contains(addr) && len(ips) < maxHosts; addr = addr.Next() {
		ips = append(ips, addr.String())
	}
	if len(ips) > 2 {
		// Skip network and broadcast addresses.
		return ips[1 : len(ips)-1]
	}
	return ips
}
