package discovery

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// SupplyInfo holds toner/supply telemetry fetched via SNMP Printer-MIB.
type SupplyInfo struct {
	Name    string `json:"name"`
	Color   string `json:"color,omitempty"`
	Level   int    `json:"level"`   // percentage 0-100, or -1 if unknown
	MaxCap  int    `json:"max_cap"` // raw max capacity
	Current int    `json:"current"` // raw current level
}

// SNMPInfo contains printer metadata discovered over SNMP v2c.
type SNMPInfo struct {
	SysDescr     string       `json:"sys_descr,omitempty"`
	Model        string       `json:"model,omitempty"`
	SerialNumber string       `json:"serial_number,omitempty"`
	Status       string       `json:"status,omitempty"`
	Supplies     []SupplyInfo `json:"supplies,omitempty"`
	Trays        []string     `json:"trays,omitempty"`
}

const (
	oidSysDescr     = "1.3.6.1.2.1.1.1.0"
	oidDeviceDescr  = "1.3.6.1.2.1.25.3.2.1.3.1"
	oidSerialNumber = "1.3.6.1.2.1.43.5.1.1.17.1"
	oidPrinterState = "1.3.6.1.2.1.25.3.5.1.1.1"
	oidSupplyDesc   = "1.3.6.1.2.1.43.11.1.1.6.1"
	oidSupplyMax    = "1.3.6.1.2.1.43.11.1.1.8.1"
	oidSupplyLevel  = "1.3.6.1.2.1.43.11.1.1.9.1"
	oidInputName    = "1.3.6.1.2.1.43.8.2.1.13.1"
)

// QuerySNMP polls standard Printer-MIB OIDs from host:port using SNMP v2c.
func QuerySNMP(ctx context.Context, host string, port int, community string, timeout time.Duration) (SNMPInfo, error) {
	if port <= 0 {
		port = 161
	}
	if community == "" {
		community = "public"
	}
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return SNMPInfo{}, err
	}
	defer func() { _ = conn.Close() }()

	info := SNMPInfo{}
	reqID := int32(1)
	get := func(oid string) (string, int64, bool) {
		reqID++
		pkt := buildSNMPGet(community, reqID, oid)
		_ = conn.SetDeadline(time.Now().Add(timeout))
		if _, err := conn.Write(pkt); err != nil {
			return "", 0, false
		}
		buf := make([]byte, 2048)
		n, err := conn.Read(buf)
		if err != nil {
			return "", 0, false
		}
		s, iv, ok := parseSNMPFirstValue(buf[:n])
		return s, iv, ok
	}

	if s, _, ok := get(oidSysDescr); ok {
		info.SysDescr = s
	}
	if s, _, ok := get(oidDeviceDescr); ok && s != "" {
		info.Model = s
	}
	if info.Model == "" && info.SysDescr != "" {
		info.Model = strings.TrimSpace(strings.Split(info.SysDescr, ";")[0])
	}
	if s, _, ok := get(oidSerialNumber); ok {
		info.SerialNumber = s
	}
	if _, state, ok := get(oidPrinterState); ok {
		switch state {
		case 3:
			info.Status = "idle"
		case 4:
			info.Status = "printing"
		case 5:
			info.Status = "warmup"
		default:
			info.Status = "unknown"
		}
	}

	if info.SysDescr == "" && info.Model == "" && info.SerialNumber == "" {
		return info, errors.New("no SNMP printer response")
	}

	// Probe up to 6 supply slots (CMYK toner, waste toner, imaging kit).
	for i := 1; i <= 6; i++ {
		desc, _, ok := get(fmt.Sprintf("%s.%d", oidSupplyDesc, i))
		if !ok || desc == "" {
			break
		}
		_, maxCap, okMax := get(fmt.Sprintf("%s.%d", oidSupplyMax, i))
		_, curLvl, okLvl := get(fmt.Sprintf("%s.%d", oidSupplyLevel, i))
		pct := -1
		if okMax && okLvl && maxCap > 0 && curLvl >= 0 {
			pct = int((curLvl * 100) / maxCap)
			if pct > 100 {
				pct = 100
			}
		}
		info.Supplies = append(info.Supplies, SupplyInfo{
			Name:    desc,
			Color:   inferSupplyColor(desc),
			Level:   pct,
			MaxCap:  int(maxCap),
			Current: int(curLvl),
		})
	}

	// Probe up to 5 input trays.
	for i := 1; i <= 5; i++ {
		name, _, ok := get(fmt.Sprintf("%s.%d", oidInputName, i))
		if !ok || name == "" {
			break
		}
		info.Trays = append(info.Trays, name)
	}

	return info, nil
}

func inferSupplyColor(desc string) string {
	d := strings.ToLower(desc)
	switch {
	case strings.Contains(d, "cyan"):
		return "cyan"
	case strings.Contains(d, "magenta"):
		return "magenta"
	case strings.Contains(d, "yellow") || strings.Contains(d, "gelb"):
		return "yellow"
	case strings.Contains(d, "black") || strings.Contains(d, "schwarz"):
		return "black"
	default:
		return ""
	}
}

func buildSNMPGet(community string, reqID int32, oid string) []byte {
	oidBytes := encodeOID(oid)
	varBind := tlv(0x30, append(tlv(0x06, oidBytes), 0x05, 0x00))
	varBindList := tlv(0x30, varBind)

	var pduBody []byte
	pduBody = append(pduBody, tlv(0x02, encodeInt32(reqID))...)
	pduBody = append(pduBody, tlv(0x02, []byte{0})...) // error-status
	pduBody = append(pduBody, tlv(0x02, []byte{0})...) // error-index
	pduBody = append(pduBody, varBindList...)
	pdu := tlv(0xA0, pduBody) // GetRequest-PDU

	var msgBody []byte
	msgBody = append(msgBody, tlv(0x02, []byte{1})...) // version v2c = 1
	msgBody = append(msgBody, tlv(0x04, []byte(community))...)
	msgBody = append(msgBody, pdu...)
	return tlv(0x30, msgBody)
}

func tlv(tag byte, value []byte) []byte {
	out := []byte{tag}
	out = append(out, encodeLength(len(value))...)
	return append(out, value...)
}

func encodeLength(l int) []byte {
	if l < 128 {
		return []byte{byte(l)}
	}
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(l))
	i := 0
	for i < 3 && b[i] == 0 {
		i++
	}
	return append([]byte{byte(0x80 | (4 - i))}, b[i:]...)
}

func encodeInt32(v int32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(v))
	i := 0
	for i < 3 && b[i] == 0 && b[i+1]&0x80 == 0 {
		i++
	}
	return b[i:]
}

func encodeOID(oid string) []byte {
	parts := strings.Split(strings.Trim(oid, "."), ".")
	if len(parts) < 2 {
		return nil
	}
	p0, _ := strconv.Atoi(parts[0])
	p1, _ := strconv.Atoi(parts[1])
	out := []byte{byte(p0*40 + p1)}
	for _, ps := range parts[2:] {
		n, err := strconv.ParseUint(ps, 10, 64)
		if err != nil {
			continue
		}
		out = append(out, encodeBase128(n)...)
	}
	return out
}

func encodeBase128(v uint64) []byte {
	if v == 0 {
		return []byte{0}
	}
	var tmp [10]byte
	i := len(tmp)
	for v > 0 {
		i--
		b := byte(v & 0x7F)
		if i < len(tmp)-1 {
			b |= 0x80
		}
		tmp[i] = b
		v >>= 7
	}
	return tmp[i:]
}

func readTLV(data []byte, off int) (tag byte, val []byte, next int, err error) {
	if off >= len(data) {
		return 0, nil, 0, errors.New("unexpected eof")
	}
	tag = data[off]
	off++
	if off >= len(data) {
		return 0, nil, 0, errors.New("unexpected eof length")
	}
	l := int(data[off])
	off++
	if l&0x80 != 0 {
		numBytes := l & 0x7F
		if numBytes == 0 || numBytes > 4 || off+numBytes > len(data) {
			return 0, nil, 0, errors.New("invalid ber length")
		}
		l = 0
		for i := 0; i < numBytes; i++ {
			l = (l << 8) | int(data[off])
			off++
		}
	}
	if off+l > len(data) {
		return 0, nil, 0, errors.New("ber value overflow")
	}
	return tag, data[off : off+l], off + l, nil
}

func parseSNMPFirstValue(packet []byte) (strVal string, intVal int64, ok bool) {
	tag, msg, _, err := readTLV(packet, 0)
	if err != nil || tag != 0x30 {
		return "", 0, false
	}
	// Skip version, community
	_, _, off, err := readTLV(msg, 0)
	if err != nil {
		return "", 0, false
	}
	_, _, off, err = readTLV(msg, off)
	if err != nil {
		return "", 0, false
	}
	tag, pdu, _, err := readTLV(msg, off)
	if err != nil || tag != 0xA2 { // GetResponse-PDU
		return "", 0, false
	}
	// Skip request-id, check error-status, skip error-index
	_, _, po, err := readTLV(pdu, 0)
	if err != nil {
		return "", 0, false
	}
	_, errStatus, po, err := readTLV(pdu, po)
	if err != nil || (len(errStatus) > 0 && errStatus[0] != 0) {
		return "", 0, false
	}
	_, _, po, err = readTLV(pdu, po)
	if err != nil {
		return "", 0, false
	}
	tag, vbl, _, err := readTLV(pdu, po)
	if err != nil || tag != 0x30 {
		return "", 0, false
	}
	tag, vb, _, err := readTLV(vbl, 0)
	if err != nil || tag != 0x30 {
		return "", 0, false
	}
	_, _, vo, err := readTLV(vb, 0) // OID
	if err != nil {
		return "", 0, false
	}
	vTag, vVal, _, err := readTLV(vb, vo)
	if err != nil {
		return "", 0, false
	}
	switch vTag {
	case 0x04: // OCTET STRING
		return strings.TrimSpace(string(bytes.Trim(vVal, "\x00"))), 0, true
	case 0x02, 0x41, 0x42: // INTEGER, Counter32, Gauge32
		var n int64
		for _, b := range vVal {
			n = (n << 8) | int64(b)
		}
		return strconv.FormatInt(n, 10), n, true
	case 0x80, 0x81, 0x82: // noSuchObject / noSuchInstance / endOfMibView
		return "", 0, false
	default:
		return "", 0, false
	}
}
