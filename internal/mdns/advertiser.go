package mdns

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
)

const (
	ippService          = "_ipp._tcp.local."
	universalSubService = "_universal._sub._ipp._tcp.local."
)

// Advertiser announces enabled bridge printers via mDNS/Bonjour for AirPrint.
type Advertiser struct {
	log       *slog.Logger
	getConfig func() config.Config

	mu   sync.Mutex
	conn *net.UDPConn
}

// NewAdvertiser creates a new AirPrint mDNS advertiser.
func NewAdvertiser(log *slog.Logger, getConfig func() config.Config) *Advertiser {
	return &Advertiser{
		log:       log.With("component", "mdns-advertiser"),
		getConfig: getConfig,
	}
}

// Run listens for mDNS queries and periodically announces enabled printers until ctx is canceled.
func (a *Advertiser) Run(ctx context.Context) {
	addr, err := net.ResolveUDPAddr("udp4", MDNSGroup)
	if err != nil {
		a.log.Error("resolve mdns multicast group failed", "err", err)
		return
	}
	conn, err := net.ListenMulticastUDP("udp4", nil, addr)
	if err != nil {
		a.log.Warn("failed to bind mdns multicast socket; airprint announcements disabled (ensure network_mode: host)", "err", err)
		return
	}
	_ = conn.SetReadBuffer(65536)

	a.mu.Lock()
	a.conn = conn
	a.mu.Unlock()

	defer func() {
		a.AnnounceAll(0) // Send goodbye packets (TTL=0).
		_ = conn.Close()
		a.mu.Lock()
		a.conn = nil
		a.mu.Unlock()
	}()

	a.log.Info("airprint mDNS advertiser started", "group", MDNSGroup)
	a.AnnounceAll(120)

	go a.readLoop(ctx, conn)

	ticker := time.NewTicker(45 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.AnnounceAll(120)
		}
	}
}

func (a *Advertiser) readLoop(ctx context.Context, conn *net.UDPConn) {
	buf := make([]byte, 9000)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		msg, err := ParseMessage(buf[:n])
		if err != nil || msg.Flags&0x8000 != 0 {
			continue // Ignore malformed packets and responses.
		}
		if a.matchesAirPrintQuery(msg.Questions) {
			a.AnnounceAll(120)
		}
	}
}

func (a *Advertiser) matchesAirPrintQuery(questions []Question) bool {
	cfg := a.getConfig()
	for _, q := range questions {
		name := strings.ToLower(strings.TrimSuffix(q.Name, "."))
		if name == "_ipp._tcp.local" ||
			name == "_universal._sub._ipp._tcp.local" ||
			name == "_services._dns-sd._udp.local" {
			return true
		}
		for _, p := range cfg.Printers {
			if !p.Enabled {
				continue
			}
			inst := strings.ToLower(strings.TrimSuffix(instanceName(p, cfg.AdvertiseSuffix), "."))
			if name == inst {
				return true
			}
		}
	}
	return false
}

// AnnounceAll sends multicast DNS response packets for all enabled printers.
func (a *Advertiser) AnnounceAll(ttl uint32) {
	cfg := a.getConfig()
	if !cfg.AdvertiseAirPrint {
		return
	}
	a.mu.Lock()
	conn := a.conn
	a.mu.Unlock()
	if conn == nil {
		return
	}

	dest, err := net.ResolveUDPAddr("udp4", MDNSGroup)
	if err != nil {
		return
	}
	host := resolveAdvertiseHost(cfg.AdvertiseHost)
	ip := resolveLocalIPv4()

	for _, p := range cfg.Printers {
		if !p.Enabled {
			continue
		}
		pkt := BuildAnnouncementWithSuffix(p, cfg.IPPPort, cfg.HTTPPort, host, ip, ttl, cfg.AdvertiseSuffix)
		if _, err := conn.WriteToUDP(pkt, dest); err != nil {
			a.log.Debug("send mdns announcement failed", "printer", p.ID, "err", err)
		}
	}
}

// BuildAnnouncement constructs an RFC 6762 AirPrint DNS-SD response packet for a single printer.
func BuildAnnouncement(p config.PrinterConfig, ippPort, httpPort int, host string, ip net.IP, ttl uint32) []byte {
	return BuildAnnouncementWithSuffix(p, ippPort, httpPort, host, ip, ttl, " (AirPrint)")
}

// BuildAnnouncementWithSuffix constructs an RFC 6762 AirPrint DNS-SD response packet with a configurable display suffix.
func BuildAnnouncementWithSuffix(p config.PrinterConfig, ippPort, httpPort int, host string, ip net.IP, ttl uint32, suffix string) []byte {
	inst := instanceName(p, suffix)
	fqdn := strings.TrimSuffix(host, ".") + ".local."
	txt := BuildAirPrintTXTWithSuffix(p, host, httpPort, suffix)

	answers := []Record{
		{Name: ippService, Type: TypePTR, Class: ClassIN, TTL: ttl, Target: inst},
		{Name: universalSubService, Type: TypePTR, Class: ClassIN, TTL: ttl, Target: inst},
		{Name: inst, Type: TypeSRV, Class: ClassCF, TTL: ttl, Target: fqdn, Port: uint16(ippPort)},
		{Name: inst, Type: TypeTXT, Class: ClassCF, TTL: ttl, TXT: txt},
	}
	if ttl > 0 {
		answers = append(answers, Record{
			Name:   "_services._dns-sd._udp.local.",
			Type:   TypePTR,
			Class:  ClassIN,
			TTL:    ttl,
			Target: ippService,
		})
	}
	var additional []Record
	if ip != nil && ip.To4() != nil {
		additional = append(additional, Record{
			Name:  fqdn,
			Type:  TypeA,
			Class: ClassCF,
			TTL:   ttl,
			IP:    ip.To4(),
		})
	}
	return Message{
		Flags:      0x8400, // QR=1, AA=1
		Answers:    answers,
		Additional: additional,
	}.Encode()
}

// BuildAirPrintTXT builds the TXT records required by iOS/iPadOS/macOS AirPrint clients.
func BuildAirPrintTXT(p config.PrinterConfig, host string, httpPort int) []string {
	return BuildAirPrintTXTWithSuffix(p, host, httpPort, " (AirPrint)")
}

// BuildAirPrintTXTWithSuffix builds the TXT records required by AirPrint clients using a distinct display name suffix.
func BuildAirPrintTXTWithSuffix(p config.PrinterConfig, host string, httpPort int, suffix string) []string {
	color := "F"
	if p.SupportsColor {
		color = "T"
	}
	duplex := "F"
	if p.SupportsDuplex {
		duplex = "T"
	}
	urf := "W8,SRGB24,CP1,RS300-600,PQ3-4-5"
	if p.SupportsDuplex {
		urf += ",DM1"
	}
	display := displayWithSuffix(p, suffix)
	product := p.Model
	if product == "" {
		product = "Lexmark CX517de"
	}
	note := p.Location
	adminURL := fmt.Sprintf("http://%s.local:%d/", strings.TrimSuffix(host, "."), httpPort)
	return []string{
		"txtvers=1",
		"qtotal=1",
		"rp=ipp/print/" + p.ID,
		"ty=" + display,
		"adminurl=" + adminURL,
		"note=" + note,
		"priority=0",
		"product=(" + product + ")",
		"pdl=application/pdf,image/urf,image/pwg-raster,image/jpeg",
		"URF=" + urf,
		"Color=" + color,
		"Duplex=" + duplex,
		"Copies=T",
		"PaperMax=legal-A4",
		"UUID=" + p.UUID,
		"kind=document,envelope,photo",
		"TLS=1.2",
	}
}

func displayWithSuffix(p config.PrinterConfig, suffix string) string {
	display := p.Name
	if display == "" {
		display = p.Model
	}
	if display == "" {
		display = p.ID
	}
	if display == "" {
		display = "Lexmark"
	}
	if suffix != "" && !strings.Contains(strings.ToLower(display), strings.ToLower(strings.TrimSpace(suffix))) {
		display += suffix
	}
	return display
}

func instanceName(p config.PrinterConfig, suffix string) string {
	name := displayWithSuffix(p, suffix)
	name = strings.ReplaceAll(name, ".", " ")
	return name + "._ipp._tcp.local."
}

func resolveAdvertiseHost(configured string) string {
	if configured != "" {
		return strings.TrimSuffix(configured, ".local")
	}
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "lexmark-airprint-bridge"
	}
	h = strings.Split(h, ".")[0]
	return config.Slugify(h)
}

func resolveLocalIPv4() net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok {
				if ip4 := ipNet.IP.To4(); ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() {
					return ip4
				}
			}
		}
	}
	return nil
}
