package jikkyo

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const MaxQueryRangeSeconds = 3 * 24 * 3600 // 3 days

var jikkyoIDPattern = regexp.MustCompile(`^jk[0-9]+$`)

// IsValidJikkyoIDFormat returns true if id looks like "jk1", "jk211", etc.
func IsValidJikkyoIDFormat(id string) bool {
	return jikkyoIDPattern.MatchString(id)
}

// Chat represents a single Niconico Jikkyo comment in kakolog API format.
type Chat struct {
	Thread    string `json:"thread,omitempty"`
	No        string `json:"no,omitempty"`
	Vpos      string `json:"vpos,omitempty"`
	Date      string `json:"date,omitempty"`
	DateUsec  string `json:"date_usec,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	Mail      string `json:"mail,omitempty"`
	Premium   string `json:"premium,omitempty"`
	Anonymity string `json:"anonymity,omitempty"`
	Deleted   string `json:"deleted,omitempty"`
	NXJikkyo  string `json:"nx_jikkyo,omitempty"`
	Yourpost  string `json:"yourpost,omitempty"`
	Content   string `json:"content,omitempty"`
}

// PacketItem wraps a Chat for JSON serialization: {"chat": {...}}.
type PacketItem struct {
	Chat Chat `json:"chat"`
}

// Packet represents the top-level JSON response of kakolog API.
type Packet struct {
	Packet []PacketItem `json:"packet"`
}

// ErrorResponse represents the error format returned by kakolog API.
type ErrorResponse struct {
	Error string `json:"error"`
}

// TimestampMicros returns the comment timestamp in microseconds since Unix epoch.
func (c Chat) TimestampMicros() (int64, bool) {
	sec, err := strconv.ParseInt(c.Date, 10, 64)
	if err != nil {
		return 0, false
	}
	var usec int64
	if c.DateUsec != "" {
		if parsed, err := strconv.ParseInt(c.DateUsec, 10, 64); err == nil {
			usec = parsed
		}
	}
	return sec*1_000_000 + usec, true
}

// Shifted returns a copy of Chat with date, date_usec, and vpos shifted by deltaMicros.
func (c Chat) Shifted(deltaMicros int64) Chat {
	out := c
	ts, ok := c.TimestampMicros()
	if !ok {
		return out
	}
	newTs := ts + deltaMicros
	newSec := newTs / 1_000_000
	newUsec := newTs % 1_000_000
	if newUsec < 0 {
		newSec--
		newUsec += 1_000_000
	}
	out.Date = strconv.FormatInt(newSec, 10)
	if c.DateUsec != "" || newUsec != 0 {
		out.DateUsec = strconv.FormatInt(newUsec, 10)
	}
	if c.Vpos != "" {
		if vpos, err := strconv.ParseInt(c.Vpos, 10, 64); err == nil {
			// vpos is in 1/100 second (10,000 microseconds)
			newVpos := vpos + deltaMicros/10_000
			if newVpos < 0 {
				newVpos = 0
			}
			out.Vpos = strconv.FormatInt(newVpos, 10)
		}
	}
	return out
}

// SortChats sorts chats chronologically by (date, date_usec), preserving stable order on ties.
func SortChats(chats []Chat) {
	sort.SliceStable(chats, func(i, j int) bool {
		ti, oki := chats[i].TimestampMicros()
		tj, okj := chats[j].TimestampMicros()
		if oki && okj && ti != tj {
			return ti < tj
		}
		return chats[i].No < chats[j].No
	})
}

// EncodeJSON renders chats into the kakolog API JSON format.
func EncodeJSON(chats []Chat) ([]byte, error) {
	items := make([]PacketItem, len(chats))
	for i, c := range chats {
		items[i] = PacketItem{Chat: c}
	}
	return json.Marshal(Packet{Packet: items})
}

// EncodeXML renders chats into the kakolog API XML format (UTF-8 without BOM, LF newlines).
func EncodeXML(chats []Chat) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	if len(chats) == 0 {
		buf.WriteString("<packet></packet>\n")
		return buf.Bytes(), nil
	}
	buf.WriteString("<packet>\n")
	for _, c := range chats {
		buf.WriteString("<chat")
		writeAttr(&buf, "thread", c.Thread)
		writeAttr(&buf, "no", c.No)
		writeAttr(&buf, "vpos", c.Vpos)
		writeAttr(&buf, "date", c.Date)
		writeAttr(&buf, "date_usec", c.DateUsec)
		writeAttr(&buf, "user_id", c.UserID)
		writeAttr(&buf, "mail", c.Mail)
		writeAttr(&buf, "premium", c.Premium)
		writeAttr(&buf, "anonymity", c.Anonymity)
		writeAttr(&buf, "deleted", c.Deleted)
		writeAttr(&buf, "nx_jikkyo", c.NXJikkyo)
		writeAttr(&buf, "yourpost", c.Yourpost)
		buf.WriteByte('>')
		_ = xml.EscapeText(&buf, []byte(sanitizeXMLText(c.Content)))
		buf.WriteString("</chat>\n")
	}
	buf.WriteString("</packet>\n")
	return buf.Bytes(), nil
}

// EncodeErrorJSON encodes an API error in JSON format.
func EncodeErrorJSON(msg string) []byte {
	b, _ := json.Marshal(ErrorResponse{Error: msg})
	return b
}

// EncodeErrorXML encodes an API error in XML format.
func EncodeErrorXML(msg string) []byte {
	var buf bytes.Buffer
	buf.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<error>")
	_ = xml.EscapeText(&buf, []byte(sanitizeXMLText(msg)))
	buf.WriteString("</error>\n")
	return buf.Bytes()
}

func writeAttr(buf *bytes.Buffer, name, val string) {
	if val == "" {
		return
	}
	buf.WriteByte(' ')
	buf.WriteString(name)
	buf.WriteString(`="`)
	_ = xml.EscapeText(buf, []byte(sanitizeXMLText(val)))
	buf.WriteByte('"')
}

// sanitizeXMLText strips XML 1.0 illegal control characters while keeping \t, \n, \r.
func sanitizeXMLText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x09 || r == 0x0A || r == 0x0D ||
			(r >= 0x20 && r <= 0xD7FF) ||
			(r >= 0xE000 && r <= 0xFFFD) ||
			(r >= 0x10000 && r <= 0x10FFFF) {
			return r
		}
		return -1
	}, s)
}

// DecodeJSON parses a kakolog JSON response, returning either chats or an UpstreamAPIError.
func DecodeJSON(data []byte) ([]Chat, error) {
	var probe struct {
		Error  string       `json:"error"`
		Packet []PacketItem `json:"packet"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("decode kakolog json: %w", err)
	}
	if probe.Error != "" {
		return nil, &UpstreamAPIError{Message: probe.Error}
	}
	chats := make([]Chat, len(probe.Packet))
	for i, item := range probe.Packet {
		chats[i] = item.Chat
	}
	return chats, nil
}

// UpstreamAPIError represents an application-level error returned by the upstream kakolog API.
type UpstreamAPIError struct {
	Message string
}

func (e *UpstreamAPIError) Error() string {
	return e.Message
}
