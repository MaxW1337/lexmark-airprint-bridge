package mdns

import (
	"encoding/binary"
	"errors"
	"net"
	"strings"
)

const (
	TypeA     uint16 = 1
	TypePTR   uint16 = 12
	TypeTXT   uint16 = 16
	TypeAAAA  uint16 = 28
	TypeSRV   uint16 = 33
	TypeANY   uint16 = 255
	ClassIN   uint16 = 1
	ClassQU   uint16 = 0x8001 // IN with unicast-response bit
	ClassCF   uint16 = 0x8001 // IN with cache-flush bit (responses)
	MDNSGroup        = "224.0.0.251:5353"
)

// Question represents a DNS question section entry.
type Question struct {
	Name  string
	Type  uint16
	Class uint16
}

// Record represents a DNS resource record.
type Record struct {
	Name   string
	Type   uint16
	Class  uint16
	TTL    uint32
	RData  []byte
	Target string   // decoded PTR/SRV target
	Port   uint16   // decoded SRV port
	TXT    []string // decoded TXT strings
	IP     net.IP   // decoded A/AAAA IP
}

// Message represents a minimal DNS/mDNS packet.
type Message struct {
	ID         uint16
	Flags      uint16
	Questions  []Question
	Answers    []Record
	Additional []Record
}

// Encode serializes a DNS/mDNS message into wire format.
func (m Message) Encode() []byte {
	var buf []byte
	hdr := make([]byte, 12)
	binary.BigEndian.PutUint16(hdr[0:2], m.ID)
	binary.BigEndian.PutUint16(hdr[2:4], m.Flags)
	binary.BigEndian.PutUint16(hdr[4:6], uint16(len(m.Questions)))
	binary.BigEndian.PutUint16(hdr[6:8], uint16(len(m.Answers)))
	binary.BigEndian.PutUint16(hdr[8:10], 0)
	binary.BigEndian.PutUint16(hdr[10:12], uint16(len(m.Additional)))
	buf = append(buf, hdr...)

	for _, q := range m.Questions {
		buf = appendName(buf, q.Name)
		tmp := make([]byte, 4)
		binary.BigEndian.PutUint16(tmp[0:2], q.Type)
		binary.BigEndian.PutUint16(tmp[2:4], q.Class)
		buf = append(buf, tmp...)
	}
	for _, rr := range m.Answers {
		buf = appendRecord(buf, rr)
	}
	for _, rr := range m.Additional {
		buf = appendRecord(buf, rr)
	}
	return buf
}

func appendRecord(buf []byte, rr Record) []byte {
	buf = appendName(buf, rr.Name)
	rdata := rr.RData
	if len(rdata) == 0 {
		switch rr.Type {
		case TypePTR:
			rdata = appendName(nil, rr.Target)
		case TypeSRV:
			srv := make([]byte, 6)
			binary.BigEndian.PutUint16(srv[4:6], rr.Port)
			rdata = appendName(srv, rr.Target)
		case TypeTXT:
			for _, s := range rr.TXT {
				if len(s) > 255 {
					s = s[:255]
				}
				rdata = append(rdata, byte(len(s)))
				rdata = append(rdata, s...)
			}
		case TypeA:
			if ip4 := rr.IP.To4(); ip4 != nil {
				rdata = ip4
			}
		case TypeAAAA:
			if ip16 := rr.IP.To16(); ip16 != nil {
				rdata = ip16
			}
		}
	}
	meta := make([]byte, 10)
	binary.BigEndian.PutUint16(meta[0:2], rr.Type)
	binary.BigEndian.PutUint16(meta[2:4], rr.Class)
	binary.BigEndian.PutUint32(meta[4:8], rr.TTL)
	binary.BigEndian.PutUint16(meta[8:10], uint16(len(rdata)))
	buf = append(buf, meta...)
	buf = append(buf, rdata...)
	return buf
}

func appendName(buf []byte, name string) []byte {
	name = strings.Trim(strings.TrimSpace(name), ".")
	if name == "" {
		return append(buf, 0)
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" {
			continue
		}
		if len(label) > 63 {
			label = label[:63]
		}
		buf = append(buf, byte(len(label)))
		buf = append(buf, label...)
	}
	return append(buf, 0)
}

// ParseMessage decodes a DNS/mDNS packet from wire format.
func ParseMessage(data []byte) (Message, error) {
	if len(data) < 12 {
		return Message{}, errors.New("dns packet too short")
	}
	m := Message{
		ID:    binary.BigEndian.Uint16(data[0:2]),
		Flags: binary.BigEndian.Uint16(data[2:4]),
	}
	qdCount := int(binary.BigEndian.Uint16(data[4:6]))
	anCount := int(binary.BigEndian.Uint16(data[6:8]))
	nsCount := int(binary.BigEndian.Uint16(data[8:10]))
	arCount := int(binary.BigEndian.Uint16(data[10:12]))

	off := 12
	for i := 0; i < qdCount; i++ {
		name, next, err := readName(data, off)
		if err != nil || next+4 > len(data) {
			return m, errors.New("invalid dns question")
		}
		m.Questions = append(m.Questions, Question{
			Name:  name,
			Type:  binary.BigEndian.Uint16(data[next : next+2]),
			Class: binary.BigEndian.Uint16(data[next+2 : next+4]),
		})
		off = next + 4
	}

	readRR := func() (Record, bool) {
		name, next, err := readName(data, off)
		if err != nil || next+10 > len(data) {
			return Record{}, false
		}
		rr := Record{
			Name:  name,
			Type:  binary.BigEndian.Uint16(data[next : next+2]),
			Class: binary.BigEndian.Uint16(data[next+2 : next+4]),
			TTL:   binary.BigEndian.Uint32(data[next+4 : next+8]),
		}
		rdLen := int(binary.BigEndian.Uint16(data[next+8 : next+10]))
		rdStart := next + 10
		if rdStart+rdLen > len(data) {
			return Record{}, false
		}
		rr.RData = append([]byte(nil), data[rdStart:rdStart+rdLen]...)
		switch rr.Type {
		case TypePTR:
			if t, _, err := readName(data, rdStart); err == nil {
				rr.Target = t
			}
		case TypeSRV:
			if rdLen >= 6 {
				rr.Port = binary.BigEndian.Uint16(data[rdStart+4 : rdStart+6])
				if t, _, err := readName(data, rdStart+6); err == nil {
					rr.Target = t
				}
			}
		case TypeTXT:
			pos := rdStart
			for pos < rdStart+rdLen {
				l := int(data[pos])
				pos++
				if pos+l > rdStart+rdLen {
					break
				}
				rr.TXT = append(rr.TXT, string(data[pos:pos+l]))
				pos += l
			}
		case TypeA:
			if rdLen == 4 {
				rr.IP = net.IPv4(data[rdStart], data[rdStart+1], data[rdStart+2], data[rdStart+3])
			}
		case TypeAAAA:
			if rdLen == 16 {
				ip := make(net.IP, 16)
				copy(ip, data[rdStart:rdStart+16])
				rr.IP = ip
			}
		}
		off = rdStart + rdLen
		return rr, true
	}

	for i := 0; i < anCount; i++ {
		rr, ok := readRR()
		if !ok {
			return m, nil
		}
		m.Answers = append(m.Answers, rr)
	}
	for i := 0; i < nsCount; i++ {
		if _, ok := readRR(); !ok {
			return m, nil
		}
	}
	for i := 0; i < arCount; i++ {
		rr, ok := readRR()
		if !ok {
			return m, nil
		}
		m.Additional = append(m.Additional, rr)
	}
	return m, nil
}

func readName(data []byte, off int) (string, int, error) {
	var labels []string
	cur := off
	next := -1
	jumps := 0
	for {
		if cur >= len(data) {
			return "", 0, errors.New("dns name overflow")
		}
		l := int(data[cur])
		if l == 0 {
			cur++
			if next == -1 {
				next = cur
			}
			break
		}
		if l&0xC0 == 0xC0 {
			if cur+1 >= len(data) {
				return "", 0, errors.New("dns pointer overflow")
			}
			ptr := int(binary.BigEndian.Uint16(data[cur:cur+2]) & 0x3FFF)
			if next == -1 {
				next = cur + 2
			}
			cur = ptr
			jumps++
			if jumps > 16 {
				return "", 0, errors.New("dns pointer loop")
			}
			continue
		}
		cur++
		if cur+l > len(data) {
			return "", 0, errors.New("dns label overflow")
		}
		labels = append(labels, string(data[cur:cur+l]))
		cur += l
	}
	return strings.Join(labels, "."), next, nil
}

// ParseTXTMap converts a slice of "key=value" TXT entries into a lowercase-keyed map.
func ParseTXTMap(entries []string) map[string]string {
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		k, v, ok := strings.Cut(e, "=")
		if !ok {
			out[strings.ToLower(strings.TrimSpace(e))] = ""
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	return out
}
