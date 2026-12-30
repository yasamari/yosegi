package jikkyo

import (
	"strings"
	"testing"
)

func TestChatShifted(t *testing.T) {
	c := Chat{
		Thread:   "lv123",
		No:       "10",
		Vpos:     "10000",
		Date:     "1700000100",
		DateUsec: "200000",
		Content:  "B",
	}

	// Shift forward by +1.9 seconds (1,900,000 us) -> 1700000102.100000, vpos +190
	fwd := c.Shifted(1_900_000)
	if fwd.Date != "1700000102" || fwd.DateUsec != "100000" || fwd.Vpos != "10190" {
		t.Fatalf("unexpected forward shift: %+v", fwd)
	}

	// Shift backward by -0.5 seconds (-500,000 us) -> 1700000099.700000, vpos -50
	bwd := c.Shifted(-500_000)
	if bwd.Date != "1700000099" || bwd.DateUsec != "700000" || bwd.Vpos != "9950" {
		t.Fatalf("unexpected backward shift: %+v", bwd)
	}
}

func TestEncodeJSONAndXML(t *testing.T) {
	emptyJSON, err := EncodeJSON(nil)
	if err != nil {
		t.Fatalf("EncodeJSON empty: %v", err)
	}
	if string(emptyJSON) != `{"packet":[]}` {
		t.Fatalf("unexpected empty json: %s", emptyJSON)
	}

	emptyXML, err := EncodeXML(nil)
	if err != nil {
		t.Fatalf("EncodeXML empty: %v", err)
	}
	if !strings.Contains(string(emptyXML), "<packet></packet>") {
		t.Fatalf("unexpected empty xml: %s", emptyXML)
	}

	chats := []Chat{
		{
			Thread:    "lv1",
			No:        "1",
			Vpos:      "100",
			Date:      "1700000005",
			DateUsec:  "123456",
			UserID:    "u1",
			Mail:      "184",
			Anonymity: "1",
			Content:   "a < b & c\x00\nline2",
		},
	}

	jsonBytes, err := EncodeJSON(chats)
	if err != nil {
		t.Fatalf("EncodeJSON: %v", err)
	}
	decoded, err := DecodeJSON(jsonBytes)
	if err != nil {
		t.Fatalf("DecodeJSON: %v", err)
	}
	if len(decoded) != 1 || decoded[0].Content != chats[0].Content {
		t.Fatalf("roundtrip mismatch: %+v", decoded)
	}

	xmlBytes, err := EncodeXML(chats)
	if err != nil {
		t.Fatalf("EncodeXML: %v", err)
	}
	xmlStr := string(xmlBytes)
	if strings.ContainsRune(xmlStr, '\x00') {
		t.Fatalf("XML should strip NUL control character")
	}
	if !strings.Contains(xmlStr, "a &lt; b &amp; c&#xA;line2") {
		t.Fatalf("XML escaping unexpected: %s", xmlStr)
	}
}

func TestSortChats(t *testing.T) {
	chats := []Chat{
		{No: "3", Date: "100", DateUsec: "500000"},
		{No: "1", Date: "100", DateUsec: "100000"},
		{No: "2", Date: "99", DateUsec: "900000"},
	}
	SortChats(chats)
	if chats[0].No != "2" || chats[1].No != "1" || chats[2].No != "3" {
		t.Fatalf("unexpected sort order: %+v", chats)
	}
}
