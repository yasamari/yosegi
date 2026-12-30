package recording

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yasamari/yosegi/internal/syobocal"
)

func TestChannelDBResolution(t *testing.T) {
	db := DefaultChannelDB()

	cases := []struct {
		nid, sid int
		want     string
	}{
		{4, 141, "jk141"},       // BS日テレ
		{4, 211, "jk211"},       // BS11
		{4, 151, "jk151"},       // BS朝日
		{4, 101, "jk101"},       // NHK BS
		{32736, 1024, "jk1"},    // NHK総合 (東京)
		{32736, 1025, "jk1"},    // NHK総合 サブch
		{32736, 25600, "jk1"},   // NHK総合 (前橋)
		{32391, 23608, "jk9"},   // TOKYO MX
		{32736, 43056, "jk13"},  // サンテレビ
		{32736, 42032, "jk14"},  // KBS京都
		{7, 333, "jk333"},       // AT-X
	}
	for _, tc := range cases {
		got, ok := db.ResolveJikkyoID(tc.nid, tc.sid)
		if !ok || got != tc.want {
			t.Errorf("ResolveJikkyoID(%d, %d) = (%q, %v), want (%q, true)", tc.nid, tc.sid, got, ok, tc.want)
		}
	}
}

func TestIndexFindAndParseChapter(t *testing.T) {
	dir := t.TempDir()

	progTxt := "\ufeff2026/04/10(金) 00:00～00:30\nBS日テレ\nアニメ　BanG Dream! It's MyGO!!!!!　＃１０\n\nOriginalNetworkID:4(0x0004)\nTransportStreamID:16592(0x40D0)\nServiceID:141(0x008D)\n"
	chapTxt := `CHAPTER01=00:00:00.000
CHAPTER01NAME=CM?
CHAPTER02=00:00:06.106
CHAPTER02NAME=CM
CHAPTER03=00:00:21.121
CHAPTER03NAME=A
CHAPTER04=00:01:04.097
CHAPTER04NAME=A10Sec
CHAPTER05=00:01:14.107
CHAPTER05NAME=CM
CHAPTER06=00:02:14.101
CHAPTER06NAME=B
CHAPTER07=00:14:03.109
CHAPTER07NAME=CM
CHAPTER08=00:15:03.136
CHAPTER08NAME=C
CHAPTER09=00:24:26.031
CHAPTER09NAME=C90Sec
CHAPTER10=00:25:56.121
CHAPTER10NAME=CM
`
	if err := os.WriteFile(filepath.Join(dir, "mygo10.ts.program.txt"), []byte(progTxt), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mygo10.hevc.chapter.txt"), []byte(chapTxt), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := NewIndex([]string{dir}, time.Minute)
	progStart := time.Date(2026, 4, 10, 0, 0, 0, 0, syobocal.JST).Unix()
	// Recording starts 6 seconds before EPG start
	reqStart := progStart - 6
	reqEnd := progStart + 1806

	tl, ok := idx.FindChapter("jk141", reqStart, reqEnd, progStart)
	if !ok {
		t.Fatalf("expected chapter match for jk141")
	}
	if len(tl.PartStarts) != 3 {
		t.Fatalf("expected 3 part starts (avant, A, B), got %+v", tl.PartStarts)
	}
	// Expected relative to EPG 00:00:00: ~15.1s, ~128.1s, ~897.1s
	wantParts := []float64{15.121, 128.101, 897.136}
	for i, w := range wantParts {
		if math.Abs(tl.PartStarts[i]-w) > 0.05 {
			t.Errorf("PartStarts[%d] = %.3f, want %.3f", i, tl.PartStarts[i], w)
		}
	}
	if len(tl.Song90Starts) != 1 || math.Abs(tl.Song90Starts[0]-1460.031) > 0.05 {
		t.Errorf("unexpected Song90Starts: %+v", tl.Song90Starts)
	}
}
