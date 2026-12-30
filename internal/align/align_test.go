package align

import (
	"fmt"
	"math"
	"strconv"
	"testing"

	"github.com/yasamari/yosegi/internal/config"
	"github.com/yasamari/yosegi/internal/jikkyo"
)

func makeChat(startUnix int64, relSec float64, content string) jikkyo.Chat {
	totalMicros := startUnix*1_000_000 + int64(math.Round(relSec*1e6))
	sec := totalMicros / 1_000_000
	usec := totalMicros % 1_000_000
	return jikkyo.Chat{
		Thread:   "lv1",
		Date:     strconv.FormatInt(sec, 10),
		DateUsec: strconv.FormatInt(usec, 10),
		Content:  content,
	}
}

func TestAlignPiecewiseTemplateAndCMClip(t *testing.T) {
	cfg := config.Default().Align
	targetStart := int64(1700000000)
	sourceStart := int64(1699900000)
	dur := int64(1800)

	// Target: A at 120s, B at 900s (60s CM)
	var target []jikkyo.Chat
	for i := range 5 {
		target = append(target, makeChat(targetStart, 120+float64(i)*0.5, "Ａ"))
		target = append(target, makeChat(targetStart, 900+float64(i)*0.5, "Bパート"))
	}

	// Source: A at 120s (delta=0), CM is 90s so B is at 930s (delta=-30s)
	var source []jikkyo.Chat
	for i := range 5 {
		source = append(source, makeChat(sourceStart, 120+float64(i)*0.5, "A"))
		source = append(source, makeChat(sourceStart, 930+float64(i)*0.5, "b"))
	}
	// Add a normal A-part comment at 500s, a source CM comment at 910s (should be clipped!),
	// and a normal B-part comment at 1000s (should shift to 970s).
	source = append(source,
		makeChat(sourceStart, 500, "A_COMMENT"),
		makeChat(sourceStart, 910, "EXCESS_CM_COMMENT"),
		makeChat(sourceStart, 1000, "B_COMMENT"),
	)

	aligned, rep := AlignComments(target, targetStart, source, sourceStart, dur, cfg)
	if rep.Method != "template" {
		t.Fatalf("expected template method, got %s", rep.Method)
	}
	if len(rep.MatchedPairs) != 2 {
		t.Fatalf("expected 2 matched pairs, got %+v", rep.MatchedPairs)
	}
	if rep.ClippedCount != 1 {
		t.Fatalf("expected 1 clipped CM comment, got %d", rep.ClippedCount)
	}

	byText := make(map[string]float64)
	for _, c := range aligned {
		ts, _ := c.TimestampMicros()
		byText[c.Content] = float64(ts)/1e6 - float64(targetStart)
	}

	if _, exists := byText["EXCESS_CM_COMMENT"]; exists {
		t.Fatalf("expected excess CM comment to be clipped")
	}
	if math.Abs(byText["A_COMMENT"]-500.0) > 1.0 {
		t.Fatalf("expected A_COMMENT near 500s, got %.2f", byText["A_COMMENT"])
	}
	if math.Abs(byText["B_COMMENT"]-970.0) > 1.0 {
		t.Fatalf("expected B_COMMENT shifted to ~970s, got %.2f", byText["B_COMMENT"])
	}
}

func TestAlignSparseTargetMatchesStrongSource(t *testing.T) {
	cfg := config.Default().Align
	targetStart := int64(1700000000)
	sourceStart := int64(1699900000)

	// Sparse rerun target: only 1 "B" comment at 940s
	target := []jikkyo.Chat{
		makeChat(targetStart, 940, "B"),
		makeChat(targetStart, 100, "hello"),
	}
	// Strong original broadcast source: 6 "B" comments around 955s (delta = -15s)
	var source []jikkyo.Chat
	for i := range 6 {
		source = append(source, makeChat(sourceStart, 955+float64(i)*0.4, "B"))
	}
	source = append(source, makeChat(sourceStart, 1000, "REACT"))

	aligned, rep := AlignComments(target, targetStart, source, sourceStart, 1800, cfg)
	if rep.Method != "template" {
		t.Fatalf("expected template alignment for sparse target, got %s", rep.Method)
	}
	var reactRel float64
	for _, c := range aligned {
		if c.Content == "REACT" {
			ts, _ := c.TimestampMicros()
			reactRel = float64(ts)/1e6 - float64(targetStart)
		}
	}
	if math.Abs(reactRel-985.0) > 2.0 {
		t.Fatalf("expected REACT near 985s, got %.2f", reactRel)
	}
}

func TestAlignXCorrFallback(t *testing.T) {
	cfg := config.Default().Align
	targetStart := int64(1700000000)
	sourceStart := int64(1699900000)

	// No template comments, only bursty reactions shifted by +20s in target vs source
	var target, source []jikkyo.Chat
	bursts := []float64{200, 450, 700, 1100, 1400}
	for bIdx, b := range bursts {
		for k := range 10 {
			sec := b + float64(k%4)
			target = append(target, makeChat(targetStart, sec+20, fmt.Sprintf("w%d_%d", bIdx, k)))
			source = append(source, makeChat(sourceStart, sec, fmt.Sprintf("s%d_%d", bIdx, k)))
		}
	}

	_, rep := AlignComments(target, targetStart, source, sourceStart, 1800, cfg)
	if rep.Method != "xcorr" {
		t.Fatalf("expected xcorr fallback, got %s (score=%.2f)", rep.Method, rep.XCorrScore)
	}
	if len(rep.Segments) != 1 || math.Abs(rep.Segments[0].DeltaSec-20.0) > 2.0 {
		t.Fatalf("expected lag ~+20s, got %+v", rep.Segments)
	}
}

func TestAlignChapterBasedWithZeroTargetComments(t *testing.T) {
	cfg := config.Default().Align
	targetStart := int64(1775746800) // e.g. BS NTV 2026-04-10 00:00
	sourceStart := int64(1775656800) // e.g. MX 2026-04-09 23:00

	// Target has 0 comments, only chapter timeline (15s head CM, A at 128s, B at 897s, ED at 1460s)
	chap := &TargetChapter{
		PartStarts:   []float64{15.1, 128.1, 897.1},
		Song90Starts: []float64{1460.0},
	}

	// Source (MX rerun with shorter CMs): start=4s, A=92s, B=826s
	var source []jikkyo.Chat
	for i := range 4 {
		source = append(source,
			makeChat(sourceStart, 4.0+float64(i)*0.5, "はじまた"),
			makeChat(sourceStart, 92.0+float64(i)*0.5, "A"),
			makeChat(sourceStart, 826.0+float64(i)*0.5, "B"),
		)
	}
	source = append(source,
		makeChat(sourceStart, 300.0, "A_REACT"),
		makeChat(sourceStart, 1000.0, "B_REACT"),
	)

	aligned, rep := AlignCommentsWithOptions(nil, targetStart, source, sourceStart, 1800, cfg, Options{
		TargetChapter: chap,
	})
	if rep.Method != "chapter" {
		t.Fatalf("expected chapter method, got %s", rep.Method)
	}
	if len(rep.MatchedPairs) != 3 {
		t.Fatalf("expected 3 matched chapter pairs (start, A, B), got %+v", rep.MatchedPairs)
	}

	byText := make(map[string]float64)
	for _, c := range aligned {
		ts, _ := c.TimestampMicros()
		byText[c.Content] = float64(ts)/1e6 - float64(targetStart)
	}
	// A shift ~= (128.1 + 4.5) - 92.45 ~= +40.15s => A_REACT near 340s
	if math.Abs(byText["A_REACT"]-340.0) > 3.0 {
		t.Fatalf("expected A_REACT near 340s, got %.2f", byText["A_REACT"])
	}
	// B shift ~= (897.1 + 4.5) - 826.45 ~= +75.15s => B_REACT near 1075s
	if math.Abs(byText["B_REACT"]-1075.0) > 3.0 {
		t.Fatalf("expected B_REACT near 1075s, got %.2f", byText["B_REACT"])
	}
}

func TestAlignEarlyBPartDetection(t *testing.T) {
	cfg := config.Default().Align
	targetStart := int64(1773932400)
	sourceStart := int64(1773842400)

	// Regression test for episodes with an unusually early B-part (e.g. live episode at ~07:20 = 440s)
	chap := &TargetChapter{
		PartStarts:   []float64{16.2, 294.2, 508.2, 1495.2},
		Song90Starts: []float64{134.2, 1405.2},
	}
	source := []jikkyo.Chat{
		makeChat(sourceStart, 255.0, "A"),
		makeChat(sourceStart, 260.0, "A"),
		makeChat(sourceStart, 441.0, "B"),
		makeChat(sourceStart, 700.0, "LIVE_SONG"),
	}

	aligned, rep := AlignCommentsWithOptions(nil, targetStart, source, sourceStart, 1800, cfg, Options{
		TargetChapter: chap,
	})
	if rep.Method != "chapter" {
		t.Fatalf("expected chapter method, got %s", rep.Method)
	}
	hasB := false
	for _, p := range rep.MatchedPairs {
		if p.Kind == AnchorB {
			hasB = true
		}
	}
	if !hasB {
		t.Fatalf("expected early B anchor (441s) to be detected, got pairs=%+v", rep.MatchedPairs)
	}
	for _, c := range aligned {
		if c.Content == "LIVE_SONG" {
			ts, _ := c.TimestampMicros()
			rel := float64(ts)/1e6 - float64(targetStart)
			// B delta ~= (508.2 + 4.5) - 441.0 = +71.7s => 700 + 71.7 = 771.7s
			if math.Abs(rel-771.7) > 3.0 {
				t.Fatalf("expected LIVE_SONG near 771.7s, got %.2f", rel)
			}
		}
	}
}
