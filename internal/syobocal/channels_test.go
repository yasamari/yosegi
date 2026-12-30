package syobocal

import (
	"testing"
	"time"
)

func TestChannelMapperHistoricalNHKBSSplit(t *testing.T) {
	m := NewChannelMapper(nil)

	// Before 2023-12-01, ChID 179 was jk103 (NHK BS Premium)
	before := time.Date(2023, 11, 1, 22, 0, 0, 0, JST)
	jk, ok := m.JikkyoIDForChID(179, before)
	if !ok || jk != "jk103" {
		t.Fatalf("expected jk103 before reorg, got %q (%v)", jk, ok)
	}

	// After 2023-12-01, ChID 179 resolves to jk101 (NHK BS)
	after := time.Date(2024, 1, 1, 22, 0, 0, 0, JST)
	jk, ok = m.JikkyoIDForChID(179, after)
	if !ok || jk != "jk101" {
		t.Fatalf("expected jk101 after reorg, got %q (%v)", jk, ok)
	}

	// TOKYO MX <-> 19, BS11 <-> 128
	if jk, ok := m.JikkyoIDForChID(19, after); !ok || jk != "jk9" {
		t.Fatalf("expected jk9 for ChID 19, got %q (%v)", jk, ok)
	}
	if jk, ok := m.JikkyoIDForChID(128, after); !ok || jk != "jk211" {
		t.Fatalf("expected jk211 for ChID 128, got %q (%v)", jk, ok)
	}
}

func TestParseProgLookupXML(t *testing.T) {
	raw := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<ProgLookupResponse>
  <Result><Code>200</Code><Message></Message></Result>
  <ProgItems>
    <ProgItem id="1">
      <PID>1</PID><TID>5053</TID><ChID>128</ChID>
      <StTime>2026-04-05 23:00:00</StTime>
      <EdTime>2026-04-05 23:30:00</EdTime>
      <Count>1</Count><Flag>10</Flag><Deleted>0</Deleted>
    </ProgItem>
  </ProgItems>
</ProgLookupResponse>`)

	progs, err := parseProgLookupXML(raw)
	if err != nil {
		t.Fatalf("parseProgLookupXML: %v", err)
	}
	if len(progs) != 1 {
		t.Fatalf("expected 1 program, got %d", len(progs))
	}
	p := progs[0]
	if p.TID != 5053 || p.ChID != 128 || p.Count != "1" || !p.IsRerun() {
		t.Fatalf("unexpected program: %+v", p)
	}
	expectedStart := time.Date(2026, 4, 5, 23, 0, 0, 0, JST)
	if !p.StartTime.Equal(expectedStart) {
		t.Fatalf("expected %v, got %v", expectedStart, p.StartTime)
	}
}
