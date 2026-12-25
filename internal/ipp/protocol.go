package ipp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// IPP Operation IDs (RFC 8011).
const (
	OpPrintJob             uint16 = 0x0002
	OpValidateJob          uint16 = 0x0004
	OpCreateJob            uint16 = 0x0005
	OpSendDocument         uint16 = 0x0006
	OpCancelJob            uint16 = 0x0008
	OpGetJobAttributes     uint16 = 0x0009
	OpGetJobs              uint16 = 0x000A
	OpGetPrinterAttributes uint16 = 0x000B
)

// IPP Status Codes.
const (
	StatusOK                     uint16 = 0x0000
	StatusOKIgnoredAttributes    uint16 = 0x0001
	StatusClientBadRequest       uint16 = 0x0400
	StatusClientNotFound         uint16 = 0x0406
	StatusClientNotPossible      uint16 = 0x0404
	StatusClientDocFormatNotSupp uint16 = 0x040A
	StatusServerInternalError    uint16 = 0x0500
	StatusServerOpNotSupported   uint16 = 0x0501
	StatusServerServiceUnavail   uint16 = 0x0502
)

// IPP Delimiter Tags.
const (
	TagOperationAttrs   byte = 0x01
	TagJobAttrs         byte = 0x02
	TagEndOfAttrs       byte = 0x03
	TagPrinterAttrs     byte = 0x04
	TagUnsupportedAttrs byte = 0x05
)

// IPP Value Tags.
const (
	TagNoValue         byte = 0x13
	TagInteger         byte = 0x21
	TagBoolean         byte = 0x22
	TagEnum            byte = 0x23
	TagOctetString     byte = 0x30
	TagDateTime        byte = 0x31
	TagResolution      byte = 0x32
	TagRangeOfInteger  byte = 0x33
	TagBegCollection   byte = 0x34
	TagTextWithLang    byte = 0x35
	TagNameWithLang    byte = 0x36
	TagEndCollection   byte = 0x37
	TagTextWithoutLang byte = 0x41
	TagNameWithoutLang byte = 0x42
	TagKeyword         byte = 0x44
	TagURI             byte = 0x45
	TagURIScheme       byte = 0x46
	TagCharset         byte = 0x47
	TagNaturalLang     byte = 0x48
	TagMimeMediaType   byte = 0x49
	TagMemberAttrName  byte = 0x4A
)

// Attribute represents a single IPP attribute (possibly multi-valued).
type Attribute struct {
	Tag    byte
	Name   string
	Values []Value
}

// Value holds a typed IPP attribute value.
type Value struct {
	Tag   byte
	Raw   []byte
	Str   string
	Int   int32
	Bool  bool
	Min   int32
	Max   int32
	ResX  int32
	ResY  int32
	Units byte
}

// Group represents a tagged group of IPP attributes.
type Group struct {
	Tag        byte
	Attributes []Attribute
}

// Message represents a decoded or outgoing IPP/1.1 or IPP/2.0 request/response.
type Message struct {
	VersionMajor byte
	VersionMinor byte
	OperationID  uint16 // also StatusCode for responses
	RequestID    int32
	Groups       []Group
	Data         []byte
}

// NewResponse creates a standard IPP response matching the request version and ID.
func NewResponse(req Message, status uint16) Message {
	maj, min := req.VersionMajor, req.VersionMinor
	if maj == 0 {
		maj, min = 2, 0
	}
	return Message{
		VersionMajor: maj,
		VersionMinor: min,
		OperationID:  status,
		RequestID:    req.RequestID,
		Groups: []Group{
			{
				Tag: TagOperationAttrs,
				Attributes: []Attribute{
					AttrCharset("attributes-charset", "utf-8"),
					AttrLang("attributes-natural-language", "en"),
				},
			},
		},
	}
}

// Helper constructors for IPP attributes.
func AttrCharset(name, val string) Attribute {
	return Attribute{Tag: TagCharset, Name: name, Values: []Value{{Tag: TagCharset, Str: val}}}
}
func AttrLang(name string, vals ...string) Attribute {
	a := Attribute{Tag: TagNaturalLang, Name: name}
	for _, v := range vals {
		a.Values = append(a.Values, Value{Tag: TagNaturalLang, Str: v})
	}
	return a
}
func AttrURI(name, val string) Attribute {
	return Attribute{Tag: TagURI, Name: name, Values: []Value{{Tag: TagURI, Str: val}}}
}
func AttrText(name, val string) Attribute {
	return Attribute{Tag: TagTextWithoutLang, Name: name, Values: []Value{{Tag: TagTextWithoutLang, Str: val}}}
}
func AttrName(name, val string) Attribute {
	return Attribute{Tag: TagNameWithoutLang, Name: name, Values: []Value{{Tag: TagNameWithoutLang, Str: val}}}
}
func AttrKeyword(name string, vals ...string) Attribute {
	a := Attribute{Tag: TagKeyword, Name: name}
	for _, v := range vals {
		a.Values = append(a.Values, Value{Tag: TagKeyword, Str: v})
	}
	return a
}
func AttrMime(name string, vals ...string) Attribute {
	a := Attribute{Tag: TagMimeMediaType, Name: name}
	for _, v := range vals {
		a.Values = append(a.Values, Value{Tag: TagMimeMediaType, Str: v})
	}
	return a
}
func AttrInt(name string, vals ...int32) Attribute {
	a := Attribute{Tag: TagInteger, Name: name}
	for _, v := range vals {
		a.Values = append(a.Values, Value{Tag: TagInteger, Int: v})
	}
	return a
}
func AttrEnum(name string, vals ...int32) Attribute {
	a := Attribute{Tag: TagEnum, Name: name}
	for _, v := range vals {
		a.Values = append(a.Values, Value{Tag: TagEnum, Int: v})
	}
	return a
}
func AttrBool(name string, val bool) Attribute {
	return Attribute{Tag: TagBoolean, Name: name, Values: []Value{{Tag: TagBoolean, Bool: val}}}
}
func AttrRange(name string, min, max int32) Attribute {
	return Attribute{Tag: TagRangeOfInteger, Name: name, Values: []Value{{Tag: TagRangeOfInteger, Min: min, Max: max}}}
}
func AttrResolution(name string, x, y int32, units byte) Attribute {
	return Attribute{Tag: TagResolution, Name: name, Values: []Value{{Tag: TagResolution, ResX: x, ResY: y, Units: units}}}
}

// GetString returns the first string value of the named attribute across all groups.
func (m Message) GetString(name string) (string, bool) {
	for _, g := range m.Groups {
		for _, a := range g.Attributes {
			if a.Name == name && len(a.Values) > 0 && a.Values[0].Str != "" {
				return a.Values[0].Str, true
			}
		}
	}
	return "", false
}

// GetInt returns the first integer/enum value of the named attribute across all groups.
func (m Message) GetInt(name string) (int32, bool) {
	for _, g := range m.Groups {
		for _, a := range g.Attributes {
			if a.Name == name && len(a.Values) > 0 {
				v := a.Values[0]
				if v.Tag == TagInteger || v.Tag == TagEnum {
					return v.Int, true
				}
			}
		}
	}
	return 0, false
}

// GetBool returns the first boolean value of the named attribute across all groups.
func (m Message) GetBool(name string) (bool, bool) {
	for _, g := range m.Groups {
		for _, a := range g.Attributes {
			if a.Name == name && len(a.Values) > 0 && a.Values[0].Tag == TagBoolean {
				return a.Values[0].Bool, true
			}
		}
	}
	return false, false
}

// Encode serializes an IPP message and its optional document payload.
func (m Message) Encode() []byte {
	var buf bytes.Buffer
	maj, min := m.VersionMajor, m.VersionMinor
	if maj == 0 {
		maj, min = 2, 0
	}
	buf.WriteByte(maj)
	buf.WriteByte(min)
	_ = binary.Write(&buf, binary.BigEndian, m.OperationID)
	_ = binary.Write(&buf, binary.BigEndian, m.RequestID)

	for _, g := range m.Groups {
		buf.WriteByte(g.Tag)
		for _, a := range g.Attributes {
			for i, v := range a.Values {
				tag := v.Tag
				if tag == 0 {
					tag = a.Tag
				}
				buf.WriteByte(tag)
				if i == 0 {
					_ = binary.Write(&buf, binary.BigEndian, uint16(len(a.Name)))
					buf.WriteString(a.Name)
				} else {
					_ = binary.Write(&buf, binary.BigEndian, uint16(0))
				}
				writeValue(&buf, tag, v)
			}
		}
	}
	buf.WriteByte(TagEndOfAttrs)
	if len(m.Data) > 0 {
		buf.Write(m.Data)
	}
	return buf.Bytes()
}

func writeValue(buf *bytes.Buffer, tag byte, v Value) {
	switch tag {
	case TagInteger, TagEnum:
		_ = binary.Write(buf, binary.BigEndian, uint16(4))
		_ = binary.Write(buf, binary.BigEndian, v.Int)
	case TagBoolean:
		_ = binary.Write(buf, binary.BigEndian, uint16(1))
		if v.Bool {
			buf.WriteByte(1)
		} else {
			buf.WriteByte(0)
		}
	case TagRangeOfInteger:
		_ = binary.Write(buf, binary.BigEndian, uint16(8))
		_ = binary.Write(buf, binary.BigEndian, v.Min)
		_ = binary.Write(buf, binary.BigEndian, v.Max)
	case TagResolution:
		_ = binary.Write(buf, binary.BigEndian, uint16(9))
		_ = binary.Write(buf, binary.BigEndian, v.ResX)
		_ = binary.Write(buf, binary.BigEndian, v.ResY)
		units := v.Units
		if units == 0 {
			units = 3 // dots per inch
		}
		buf.WriteByte(units)
	case TagNoValue:
		_ = binary.Write(buf, binary.BigEndian, uint16(0))
	default:
		if len(v.Raw) > 0 {
			_ = binary.Write(buf, binary.BigEndian, uint16(len(v.Raw)))
			buf.Write(v.Raw)
		} else {
			_ = binary.Write(buf, binary.BigEndian, uint16(len(v.Str)))
			buf.WriteString(v.Str)
		}
	}
}

// ParseMessage decodes an IPP binary request or response from r.
func ParseMessage(r io.Reader) (Message, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return Message{}, err
	}
	if len(raw) < 9 {
		return Message{}, errors.New("ipp message too short")
	}
	msg := Message{
		VersionMajor: raw[0],
		VersionMinor: raw[1],
		OperationID:  binary.BigEndian.Uint16(raw[2:4]),
		RequestID:    int32(binary.BigEndian.Uint32(raw[4:8])),
	}

	off := 8
	var curGroup *Group
	var curAttr *Attribute

	for off < len(raw) {
		tag := raw[off]
		off++
		if tag == TagEndOfAttrs {
			if off < len(raw) {
				msg.Data = raw[off:]
			}
			return msg, nil
		}
		if tag <= 0x0F {
			msg.Groups = append(msg.Groups, Group{Tag: tag})
			curGroup = &msg.Groups[len(msg.Groups)-1]
			curAttr = nil
			continue
		}
		if off+2 > len(raw) {
			return msg, errors.New("ipp truncated name length")
		}
		nameLen := int(binary.BigEndian.Uint16(raw[off : off+2]))
		off += 2
		if off+nameLen > len(raw) {
			return msg, errors.New("ipp truncated name")
		}
		name := string(raw[off : off+nameLen])
		off += nameLen

		if off+2 > len(raw) {
			return msg, errors.New("ipp truncated value length")
		}
		valLen := int(binary.BigEndian.Uint16(raw[off : off+2]))
		off += 2
		if off+valLen > len(raw) {
			return msg, errors.New("ipp truncated value")
		}
		valBytes := raw[off : off+valLen]
		off += valLen

		v := Value{Tag: tag, Raw: append([]byte(nil), valBytes...)}
		switch tag {
		case TagInteger, TagEnum:
			if valLen == 4 {
				v.Int = int32(binary.BigEndian.Uint32(valBytes))
			}
		case TagBoolean:
			if valLen == 1 {
				v.Bool = valBytes[0] != 0
			}
		case TagRangeOfInteger:
			if valLen == 8 {
				v.Min = int32(binary.BigEndian.Uint32(valBytes[0:4]))
				v.Max = int32(binary.BigEndian.Uint32(valBytes[4:8]))
			}
		case TagResolution:
			if valLen == 9 {
				v.ResX = int32(binary.BigEndian.Uint32(valBytes[0:4]))
				v.ResY = int32(binary.BigEndian.Uint32(valBytes[4:8]))
				v.Units = valBytes[8]
			}
		default:
			v.Str = string(valBytes)
		}

		if curGroup == nil {
			msg.Groups = append(msg.Groups, Group{Tag: TagOperationAttrs})
			curGroup = &msg.Groups[len(msg.Groups)-1]
		}
		if name != "" {
			curGroup.Attributes = append(curGroup.Attributes, Attribute{
				Tag:    tag,
				Name:   name,
				Values: []Value{v},
			})
			curAttr = &curGroup.Attributes[len(curGroup.Attributes)-1]
		} else if curAttr != nil {
			curAttr.Values = append(curAttr.Values, v)
		}
	}
	return msg, fmt.Errorf("ipp missing end-of-attributes tag")
}
