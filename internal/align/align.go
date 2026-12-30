package align

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/yasamari/yosegi/internal/config"
	"github.com/yasamari/yosegi/internal/jikkyo"
)

// AnchorKind identifies a structural marker commonly posted in Niconico Jikkyo anime broadcasts.
type AnchorKind string

const (
	AnchorStart AnchorKind = "start"
	AnchorOP    AnchorKind = "op"
	AnchorA     AnchorKind = "A"
	AnchorB     AnchorKind = "B"
	AnchorC     AnchorKind = "C"
	AnchorED    AnchorKind = "ed"
	AnchorMata  AnchorKind = "mata"
)

type anchorSpec struct {
	kind     AnchorKind
	pattern  *regexp.Regexp
	minFrac  float64 // min fraction of program duration (negative allowed for pre-start)
	maxFrac  float64 // max fraction of program duration
	priority int     // higher wins when two anchors are very close
}

var anchorSpecs = []anchorSpec{
	{
		kind:     AnchorStart,
		pattern:  regexp.MustCompile(`^(はじまた|始まった|始まったー|きた+|ｷﾀ.*|キタ+|待機完了)$`),
		minFrac:  -0.02,
		maxFrac:  0.12,
		priority: 1,
	},
	{
		kind:     AnchorOP,
		pattern:  regexp.MustCompile(`^(op|opきた|opｷﾀ)$`),
		minFrac:  0.00,
		maxFrac:  0.40,
		priority: 2,
	},
	{
		kind:     AnchorA,
		pattern:  regexp.MustCompile(`^a(パート|パ)?$`),
		minFrac:  0.00,
		maxFrac:  0.45,
		priority: 5,
	},
	{
		kind:     AnchorB,
		pattern:  regexp.MustCompile(`^b(パート|パ)?$`),
		minFrac:  0.15,
		maxFrac:  0.85,
		priority: 6,
	},
	{
		kind:     AnchorC,
		pattern:  regexp.MustCompile(`^c(パート|パ)?$`),
		minFrac:  0.60,
		maxFrac:  1.05,
		priority: 5,
	},
	{
		kind:     AnchorED,
		pattern:  regexp.MustCompile(`^(ed|edきた|edｷﾀ)$`),
		minFrac:  0.65,
		maxFrac:  1.05,
		priority: 2,
	},
	{
		kind:     AnchorMata,
		pattern:  regexp.MustCompile(`^(また|またー|また来週|またらいしゅう|おつ|乙)$`),
		minFrac:  0.70,
		maxFrac:  1.08,
		priority: 1,
	},
}

// DetectedAnchor represents a cluster peak of a template comment relative to program start.
type DetectedAnchor struct {
	Kind       AnchorKind `json:"kind"`
	RelSec     float64    `json:"rel_sec"`
	ClusterCnt int        `json:"cluster_count"`
	TotalCnt   int        `json:"total_count"`
}

// AnchorPair links a matched anchor between target and source broadcasts.
type AnchorPair struct {
	Kind        AnchorKind `json:"kind"`
	TargetSec   float64    `json:"target_sec"`
	SourceSec   float64    `json:"source_sec"`
	DeltaSec    float64    `json:"delta_sec"` // target_sec - source_sec
	TargetCount int        `json:"target_count"`
	SourceCount int        `json:"source_count"`
}

// Segment describes a piecewise-constant timing adjustment applied to source comments.
type Segment struct {
	SourceFromSec float64    `json:"source_from_sec"`
	SourceToSec   float64    `json:"source_to_sec"`
	DeltaSec      float64    `json:"delta_sec"`
	AnchorKind    AnchorKind `json:"anchor_kind,omitempty"`
}

// TargetChapter supplies structural chapter markers extracted from a local recording's .chapter.txt
// so alignment stays accurate even when the target broadcast has zero/sparse comments.
type TargetChapter struct {
	ChapterPath  string    `json:"chapter_path,omitempty"`
	PartStarts   []float64 `json:"part_starts,omitempty"`
	Song90Starts []float64 `json:"song90_starts,omitempty"`
}

// Options carries optional auxiliary signals for alignment.
type Options struct {
	TargetChapter *TargetChapter
}

// Report captures diagnostics of how a source broadcast was aligned to the target broadcast.
type Report struct {
	Method        string           `json:"method"` // "template", "chapter", "xcorr", "simple", "disabled", or "relay:<method>"
	TargetAnchors []DetectedAnchor `json:"target_anchors,omitempty"`
	SourceAnchors []DetectedAnchor `json:"source_anchors,omitempty"`
	MatchedPairs  []AnchorPair     `json:"matched_pairs,omitempty"`
	Segments      []Segment        `json:"segments,omitempty"`
	XCorrScore    float64          `json:"xcorr_score,omitempty"`
	ClippedCount  int              `json:"clipped_count"`
}

const (
	// People typically type "B" 2-6 seconds after B-part starts; switching segments 8s before
	// the anchor ensures the opening seconds of B-part also receive B-part's shift.
	segmentLeadInSec = 8.0
	// Default broadcast + human typing latency after a visual cut/chapter boundary when posting "A"/"B"/"OP"/"ED".
	defaultChapterReactionLagSec = 4.5
	// Minimum spacing between adjacent piecewise segments to avoid over-segmentation.
	minSegmentSpacingSec = 60.0
	// Target broadcasts with fewer comments than this may allow single-hit template anchors
	// when matched against a strong cluster on the source side.
	sparseCommentThreshold = 500
)

// AlignComments aligns sourceChats (from a broadcast starting at sourceStartUnix)
// onto the timeline of targetChats (from a broadcast starting at targetStartUnix).
func AlignComments(
	targetChats []jikkyo.Chat,
	targetStartUnix int64,
	sourceChats []jikkyo.Chat,
	sourceStartUnix int64,
	durationSec int64,
	cfg config.AlignConfig,
) ([]jikkyo.Chat, Report) {
	return AlignCommentsWithOptions(targetChats, targetStartUnix, sourceChats, sourceStartUnix, durationSec, cfg, Options{})
}

// AlignCommentsWithOptions aligns sourceChats onto targetChats, optionally leveraging local recording chapters.
func AlignCommentsWithOptions(
	targetChats []jikkyo.Chat,
	targetStartUnix int64,
	sourceChats []jikkyo.Chat,
	sourceStartUnix int64,
	durationSec int64,
	cfg config.AlignConfig,
	opts Options,
) ([]jikkyo.Chat, Report) {
	baseDeltaSec := float64(targetStartUnix - sourceStartUnix)
	if durationSec <= 0 {
		durationSec = 1800
	}

	if !cfg.Enabled || len(sourceChats) == 0 {
		out := shiftSimple(sourceChats, baseDeltaSec)
		method := "simple"
		if !cfg.Enabled {
			method = "disabled"
		}
		return out, Report{
			Method: method,
			Segments: []Segment{
				{SourceFromSec: 0, SourceToSec: float64(durationSec), DeltaSec: 0},
			},
		}
	}

	targetAnchors := DetectAnchors(targetChats, targetStartUnix, durationSec, cfg)
	sourceAnchors := DetectAnchors(sourceChats, sourceStartUnix, durationSec, cfg)

	pairs := matchAnchors(
		targetAnchors, len(targetChats),
		sourceAnchors, len(sourceChats),
		cfg,
	)

	// If local chapter markers are available, match strong source anchors against them.
	// Use chapter alignment when target template matching found no pairs, or when target comments
	// are sparse and chapter matching yields strictly more multi-part anchor pairs.
	if opts.TargetChapter != nil {
		chapPairs := matchChapterAnchors(opts.TargetChapter, sourceAnchors, float64(durationSec), cfg)
		useChapter := len(chapPairs) > 0 && (len(pairs) == 0 || (len(targetChats) < sparseCommentThreshold && len(chapPairs) > len(pairs)))
		if useChapter {
			segments := buildSegments(chapPairs, float64(durationSec))
			aligned, clipped := applySegments(sourceChats, targetStartUnix, sourceStartUnix, segments, cfg.ClipOverlapCM)
			return aligned, Report{
				Method:        "chapter",
				TargetAnchors: targetAnchors,
				SourceAnchors: sourceAnchors,
				MatchedPairs:  chapPairs,
				Segments:      segments,
				ClippedCount:  clipped,
			}
		}
	}

	if len(pairs) > 0 {
		segments := buildSegments(pairs, float64(durationSec))
		aligned, clipped := applySegments(sourceChats, targetStartUnix, sourceStartUnix, segments, cfg.ClipOverlapCM)
		return aligned, Report{
			Method:        "template",
			TargetAnchors: targetAnchors,
			SourceAnchors: sourceAnchors,
			MatchedPairs:  pairs,
			Segments:      segments,
			ClippedCount:  clipped,
		}
	}

	// Stage 2: Comment-activity cross-correlation fallback
	if cfg.EnableXCorrFallback && len(targetChats) >= 30 && len(sourceChats) >= 30 {
		if lag, score, ok := estimateXCorrLag(targetChats, targetStartUnix, sourceChats, sourceStartUnix, durationSec, cfg.MaxShiftSeconds, cfg.MinXCorrScore); ok {
			segments := []Segment{
				{SourceFromSec: 0, SourceToSec: float64(durationSec), DeltaSec: lag},
			}
			aligned, clipped := applySegments(sourceChats, targetStartUnix, sourceStartUnix, segments, false)
			return aligned, Report{
				Method:        "xcorr",
				TargetAnchors: targetAnchors,
				SourceAnchors: sourceAnchors,
				Segments:      segments,
				XCorrScore:    score,
				ClippedCount:  clipped,
			}
		}
	}

	// Stage 3: Safe fallback to Syobocal start-time difference only
	out := shiftSimple(sourceChats, baseDeltaSec)
	return out, Report{
		Method:        "simple",
		TargetAnchors: targetAnchors,
		SourceAnchors: sourceAnchors,
		Segments: []Segment{
			{SourceFromSec: 0, SourceToSec: float64(durationSec), DeltaSec: 0},
		},
	}
}

// DetectAnchors extracts template comment peaks for a single broadcast.
func DetectAnchors(chats []jikkyo.Chat, startUnix, durationSec int64, cfg config.AlignConfig) []DetectedAnchor {
	hits := make(map[AnchorKind][]float64, len(anchorSpecs))
	dur := float64(durationSec)

	for _, c := range chats {
		if c.Deleted == "1" {
			continue
		}
		tsMicros, ok := c.TimestampMicros()
		if !ok {
			continue
		}
		rel := float64(tsMicros)/1e6 - float64(startUnix)
		norm := normalizeComment(c.Content)
		if norm == "" {
			continue
		}
		for _, spec := range anchorSpecs {
			if rel < spec.minFrac*dur || rel > spec.maxFrac*dur {
				continue
			}
			if spec.pattern.MatchString(norm) {
				hits[spec.kind] = append(hits[spec.kind], rel)
				break
			}
		}
	}

	win := float64(cfg.WindowSeconds)
	if win < 1 {
		win = 6
	}

	var anchors []DetectedAnchor
	for _, spec := range anchorSpecs {
		times := hits[spec.kind]
		if len(times) == 0 {
			continue
		}
		sort.Float64s(times)
		bestMedian, bestCount := bestSlidingCluster(times, win)
		anchors = append(anchors, DetectedAnchor{
			Kind:       spec.kind,
			RelSec:     bestMedian,
			ClusterCnt: bestCount,
			TotalCnt:   len(times),
		})
	}
	return anchors
}

// bestSlidingCluster finds the window of width win containing the most timestamps,
// breaking ties by tighter spread, and returns the 30th-percentile onset timestamp and count.
// Using the onset (rather than mean/median) resists right-skewed late posts after a scene cut.
func bestSlidingCluster(sorted []float64, win float64) (float64, int) {
	bestStart, bestEnd := 0, 0
	bestCount := 0
	bestSpread := math.MaxFloat64

	r := 0
	for l := range sorted {
		for r < len(sorted) && sorted[r]-sorted[l] <= win {
			r++
		}
		cnt := r - l
		spread := sorted[r-1] - sorted[l]
		if cnt > bestCount || (cnt == bestCount && spread < bestSpread) {
			bestCount = cnt
			bestSpread = spread
			bestStart = l
			bestEnd = r
		}
	}
	cluster := sorted[bestStart:bestEnd]
	if len(cluster) == 1 {
		return cluster[0], bestCount
	}
	pos := 0.30 * float64(len(cluster)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	frac := pos - float64(lo)
	return cluster[lo]*(1-frac) + cluster[hi]*frac, bestCount
}

func matchAnchors(
	targetAnchors []DetectedAnchor, targetTotal int,
	sourceAnchors []DetectedAnchor, sourceTotal int,
	cfg config.AlignConfig,
) []AnchorPair {
	minCluster := max(cfg.MinClusterComments, 1)
	maxShift := float64(cfg.MaxShiftSeconds)
	maxPartDelta := float64(cfg.MaxPartDeltaSeconds)

	tMap := make(map[AnchorKind]DetectedAnchor, len(targetAnchors))
	for _, a := range targetAnchors {
		tMap[a.Kind] = a
	}
	sMap := make(map[AnchorKind]DetectedAnchor, len(sourceAnchors))
	for _, a := range sourceAnchors {
		sMap[a.Kind] = a
	}

	prioMap := make(map[AnchorKind]int, len(anchorSpecs))
	for _, sp := range anchorSpecs {
		prioMap[sp.kind] = sp.priority
	}

	var candidates []AnchorPair
	for _, sp := range anchorSpecs {
		ta, okT := tMap[sp.kind]
		sa, okS := sMap[sp.kind]
		if !okT || !okS {
			continue
		}

		// Require cluster density; allow a unique single-hit anchor on a sparse broadcast
		// if the other broadcast has a strong cluster for the same template.
		strongT := ta.ClusterCnt >= minCluster
		strongS := sa.ClusterCnt >= minCluster
		uniqueSparseT := targetTotal < sparseCommentThreshold && ta.TotalCnt == 1 && ta.ClusterCnt == 1 && strongS
		uniqueSparseS := sourceTotal < sparseCommentThreshold && sa.TotalCnt == 1 && sa.ClusterCnt == 1 && strongT

		// For low-priority generic templates ("start", "mata"), require strong clusters on both sides.
		if sp.priority <= 1 && !(strongT && strongS) {
			continue
		}
		if !(strongT && strongS) && !uniqueSparseT && !uniqueSparseS {
			continue
		}

		delta := ta.RelSec - sa.RelSec
		if math.Abs(delta) > maxShift {
			continue
		}

		candidates = append(candidates, AnchorPair{
			Kind:        sp.kind,
			TargetSec:   ta.RelSec,
			SourceSec:   sa.RelSec,
			DeltaSec:    delta,
			TargetCount: ta.ClusterCnt,
			SourceCount: sa.ClusterCnt,
		})
	}

	if len(candidates) == 0 {
		return nil
	}

	// Sort by source timeline order
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].SourceSec < candidates[j].SourceSec
	})

	// Deduplicate nearby anchors (keeping higher priority / higher cluster support)
	// and enforce monotonic target order + bounded inter-part delta change.
	var selected []AnchorPair
	for _, c := range candidates {
		if len(selected) == 0 {
			selected = append(selected, c)
			continue
		}
		prev := selected[len(selected)-1]
		if c.SourceSec-prev.SourceSec < minSegmentSpacingSec {
			// Two anchors within the same part: keep the stronger/higher-priority one
			if pairScore(c, prioMap) > pairScore(prev, prioMap) {
				selected[len(selected)-1] = c
			}
			continue
		}
		if c.TargetSec <= prev.TargetSec {
			// Non-monotonic; keep stronger
			if pairScore(c, prioMap) > pairScore(prev, prioMap) {
				selected[len(selected)-1] = c
			}
			continue
		}
		if math.Abs(c.DeltaSec-prev.DeltaSec) > maxPartDelta {
			// Unrealistic jump between parts; skip weaker outlier
			continue
		}
		selected = append(selected, c)
	}
	return selected
}

func pairScore(p AnchorPair, prioMap map[AnchorKind]int) float64 {
	return float64(prioMap[p.Kind])*100.0 + float64(min(p.TargetCount, p.SourceCount))*10.0 + float64(p.TargetCount+p.SourceCount)
}

// matchChapterAnchors pairs strong source template anchors with structural boundaries
// from a local recording's .chapter.txt (PartStarts for start/A/B/C and Song90Starts for OP/ED).
func matchChapterAnchors(chap *TargetChapter, sourceAnchors []DetectedAnchor, durationSec float64, cfg config.AlignConfig) []AnchorPair {
	if chap == nil || (len(chap.PartStarts) == 0 && len(chap.Song90Starts) == 0) {
		return nil
	}
	minCluster := max(cfg.MinClusterComments, 2)
	maxShift := float64(cfg.MaxShiftSeconds)
	maxPartDelta := float64(cfg.MaxPartDeltaSeconds)
	reactionLag := cfg.ChapterReactionLagSeconds
	if reactionLag <= 0 {
		reactionLag = defaultChapterReactionLagSec
	}

	prioMap := make(map[AnchorKind]int, len(anchorSpecs))
	specMap := make(map[AnchorKind]anchorSpec, len(anchorSpecs))
	for _, sp := range anchorSpecs {
		prioMap[sp.kind] = sp.priority
		specMap[sp.kind] = sp
	}

	var partSources []DetectedAnchor
	var songSources []DetectedAnchor
	hasEarlyStart := false
	for _, a := range sourceAnchors {
		isStrong := a.ClusterCnt >= minCluster
		// "A"/"B"/"C" are strict exact-match templates; a unique single occurrence on the source
		// broadcast is still a reliable part marker when verified against real chapter boundaries.
		isUniquePartMarker := (a.Kind == AnchorA || a.Kind == AnchorB || a.Kind == AnchorC) && a.TotalCnt == 1 && a.ClusterCnt == 1
		if !isStrong && !isUniquePartMarker {
			continue
		}
		switch a.Kind {
		case AnchorStart:
			hasEarlyStart = true
			partSources = append(partSources, a)
		case AnchorA, AnchorB, AnchorC:
			partSources = append(partSources, a)
		case AnchorOP, AnchorED:
			songSources = append(songSources, a)
		}
	}

	sort.Slice(partSources, func(i, j int) bool {
		return partSources[i].RelSec < partSources[j].RelSec
	})

	// Search monotonic assignments from partSources -> chap.PartStarts maximizing
	// (matched count, total priority, -delta jumps, -total |delta|).
	var bestPartPairs []AnchorPair
	bestScore := -1e18

	var dfs func(si, pi int, cur []AnchorPair)
	dfs = func(si, pi int, cur []AnchorPair) {
		if si == len(partSources) {
			if len(cur) == 0 {
				return
			}
			sc := scoreChapterAssignment(cur, prioMap)
			if sc > bestScore {
				bestScore = sc
				bestPartPairs = append([]AnchorPair(nil), cur...)
			}
			return
		}

		// Option 1: skip this source anchor
		dfs(si+1, pi, cur)

		// Option 2: match partSources[si] to chap.PartStarts[j] for j >= pi
		src := partSources[si]
		sp := specMap[src.Kind]
		for j := pi; j < len(chap.PartStarts); j++ {
			targetPart := chap.PartStarts[j]

			// "start" only maps to the very first main-content chapter (avant / show start).
			if src.Kind == AnchorStart && j != 0 {
				continue
			}
			// If an avant ("start") exists well before "A", don't map "A" onto PartStarts[0].
			if src.Kind == AnchorA && j == 0 && hasEarlyStart && src.RelSec > 30.0 {
				continue
			}
			if targetPart < sp.minFrac*durationSec-30.0 || targetPart > sp.maxFrac*durationSec+30.0 {
				continue
			}

			expectedTargetComment := targetPart + reactionLag
			delta := expectedTargetComment - src.RelSec
			if math.Abs(delta) > maxShift {
				continue
			}
			if len(cur) > 0 {
				prev := cur[len(cur)-1]
				if math.Abs(delta-prev.DeltaSec) > maxPartDelta {
					continue
				}
			}

			next := append(cur, AnchorPair{
				Kind:        src.Kind,
				TargetSec:   expectedTargetComment,
				SourceSec:   src.RelSec,
				DeltaSec:    delta,
				TargetCount: 1,
				SourceCount: src.ClusterCnt,
			})
			dfs(si+1, j+1, next)
		}
	}
	dfs(0, 0, nil)

	// Also match OP / ED anchors against 90-second song chapters (e.g. A90Sec, C90Sec).
	var combined []AnchorPair
	combined = append(combined, bestPartPairs...)
	for _, src := range songSources {
		sp := specMap[src.Kind]
		bestDelta := math.MaxFloat64
		var bestPair AnchorPair
		found := false
		for _, songStart := range chap.Song90Starts {
			if songStart < sp.minFrac*durationSec-30.0 || songStart > sp.maxFrac*durationSec+30.0 {
				continue
			}
			expectedTargetComment := songStart + reactionLag
			delta := expectedTargetComment - src.RelSec
			if math.Abs(delta) > maxShift {
				continue
			}
			// Prefer a song match consistent with already-matched part deltas if any.
			penalty := math.Abs(delta)
			if len(bestPartPairs) > 0 {
				minDiff := math.MaxFloat64
				for _, pp := range bestPartPairs {
					if d := math.Abs(delta - pp.DeltaSec); d < minDiff {
						minDiff = d
					}
				}
				if minDiff > maxPartDelta {
					continue
				}
				penalty = minDiff*2.0 + math.Abs(delta)*0.1
			}
			if penalty < bestDelta {
				bestDelta = penalty
				bestPair = AnchorPair{
					Kind:        src.Kind,
					TargetSec:   expectedTargetComment,
					SourceSec:   src.RelSec,
					DeltaSec:    delta,
					TargetCount: 1,
					SourceCount: src.ClusterCnt,
				}
				found = true
			}
		}
		if found {
			combined = append(combined, bestPair)
		}
	}

	if len(combined) == 0 {
		return nil
	}

	sort.Slice(combined, func(i, j int) bool {
		return combined[i].SourceSec < combined[j].SourceSec
	})

	// Deduplicate closely spaced anchors and verify monotonic order / bounded jumps.
	var selected []AnchorPair
	for _, c := range combined {
		if len(selected) == 0 {
			selected = append(selected, c)
			continue
		}
		prev := selected[len(selected)-1]
		if c.SourceSec-prev.SourceSec < minSegmentSpacingSec {
			if pairScore(c, prioMap) > pairScore(prev, prioMap) {
				selected[len(selected)-1] = c
			}
			continue
		}
		if c.TargetSec <= prev.TargetSec {
			continue
		}
		if math.Abs(c.DeltaSec-prev.DeltaSec) > maxPartDelta {
			continue
		}
		selected = append(selected, c)
	}
	return selected
}

func scoreChapterAssignment(pairs []AnchorPair, prioMap map[AnchorKind]int) float64 {
	var score float64
	for i, p := range pairs {
		score += 1000.0 + float64(prioMap[p.Kind])*50.0 + float64(p.SourceCount)*2.0
		score -= math.Abs(p.DeltaSec) * 0.2
		if i > 0 {
			score -= math.Abs(p.DeltaSec-pairs[i-1].DeltaSec) * 1.5
		}
	}
	return score
}

func buildSegments(pairs []AnchorPair, durationSec float64) []Segment {
	segments := make([]Segment, len(pairs))
	for i, p := range pairs {
		from := 0.0
		if i > 0 {
			from = math.Max(0, p.SourceSec-segmentLeadInSec)
		}
		to := durationSec + 600.0 // generous tail margin for recording end margin
		if i+1 < len(pairs) {
			to = math.Max(from, pairs[i+1].SourceSec-segmentLeadInSec)
		}
		segments[i] = Segment{
			SourceFromSec: from,
			SourceToSec:   to,
			DeltaSec:      p.DeltaSec,
			AnchorKind:    p.Kind,
		}
	}
	return segments
}

func applySegments(
	sourceChats []jikkyo.Chat,
	targetStartUnix, sourceStartUnix int64,
	segments []Segment,
	clipOverlapCM bool,
) ([]jikkyo.Chat, int) {
	baseDeltaSec := float64(targetStartUnix - sourceStartUnix)
	out := make([]jikkyo.Chat, 0, len(sourceChats))
	clipped := 0

	for _, c := range sourceChats {
		tsMicros, ok := c.TimestampMicros()
		if !ok {
			continue
		}
		relSrc := float64(tsMicros)/1e6 - float64(sourceStartUnix)

		// Find active segment
		segIdx := len(segments) - 1
		for i, seg := range segments {
			if relSrc < seg.SourceToSec {
				segIdx = i
				break
			}
		}
		seg := segments[segIdx]

		// Clip excess source CM comments that would otherwise spill into the next target part
		if clipOverlapCM && segIdx+1 < len(segments) {
			nextSeg := segments[segIdx+1]
			nextTargetBoundary := nextSeg.SourceFromSec + nextSeg.DeltaSec
			shiftedTargetRel := relSrc + seg.DeltaSec
			if shiftedTargetRel >= nextTargetBoundary {
				clipped++
				continue
			}
		}

		totalDeltaMicros := int64(math.Round((baseDeltaSec + seg.DeltaSec) * 1e6))
		out = append(out, c.Shifted(totalDeltaMicros))
	}
	return out, clipped
}

func shiftSimple(chats []jikkyo.Chat, baseDeltaSec float64) []jikkyo.Chat {
	deltaMicros := int64(math.Round(baseDeltaSec * 1e6))
	out := make([]jikkyo.Chat, len(chats))
	for i, c := range chats {
		out[i] = c.Shifted(deltaMicros)
	}
	return out
}

// normalizeComment converts full-width ASCII alphanumerics to half-width lowercase and trims whitespace/punctuation.
func normalizeComment(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= 'Ａ' && r <= 'Ｚ':
			b.WriteRune(r - 'Ａ' + 'a')
		case r >= 'ａ' && r <= 'ｚ':
			b.WriteRune(r - 'ａ' + 'a')
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r - 'A' + 'a')
		case r >= '０' && r <= '９':
			b.WriteRune(r - '０' + '0')
		case r == '　':
			b.WriteByte(' ')
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	res := strings.TrimSpace(b.String())
	res = strings.TrimRight(res, "!！?？。・、.…")
	return strings.TrimSpace(res)
}

// estimateXCorrLag computes the integer-second lag maximizing Pearson correlation
// between smoothed 1-second comment activity histograms of target and source.
func estimateXCorrLag(
	targetChats []jikkyo.Chat, targetStartUnix int64,
	sourceChats []jikkyo.Chat, sourceStartUnix int64,
	durationSec int64,
	maxShiftSec int,
	minScore float64,
) (float64, float64, bool) {
	n := int(durationSec)
	if n < 60 {
		return 0, 0, false
	}
	tHist := smoothHistogram(buildHistogram(targetChats, targetStartUnix, n))
	sHist := smoothHistogram(buildHistogram(sourceChats, sourceStartUnix, n))

	maxLag := min(maxShiftSec, n/4)
	bestLag := 0
	bestScore := -1.0

	for lag := -maxLag; lag <= maxLag; lag++ {
		// lag = target_sec - source_sec => tHist[i + lag] aligns with sHist[i]
		score := pearsonAtLag(tHist, sHist, lag)
		if score > bestScore {
			bestScore = score
			bestLag = lag
		}
	}
	if bestScore < minScore {
		return 0, bestScore, false
	}
	return float64(bestLag), bestScore, true
}

func buildHistogram(chats []jikkyo.Chat, startUnix int64, n int) []float64 {
	h := make([]float64, n)
	for _, c := range chats {
		if c.Deleted == "1" {
			continue
		}
		ts, ok := c.TimestampMicros()
		if !ok {
			continue
		}
		sec := int(ts/1_000_000 - startUnix)
		if sec >= 0 && sec < n {
			h[sec] += 1.0
		}
	}
	return h
}

func smoothHistogram(h []float64) []float64 {
	n := len(h)
	out := make([]float64, n)
	for i := range n {
		sum := h[i]
		cnt := 1.0
		if i > 0 {
			sum += h[i-1]
			cnt++
		}
		if i+1 < n {
			sum += h[i+1]
			cnt++
		}
		out[i] = sum / cnt
	}
	return out
}

func pearsonAtLag(t, s []float64, lag int) float64 {
	n := len(s)
	start := max(0, -lag)
	end := min(n, n-lag)
	count := end - start
	if count < 30 {
		return -1
	}

	var sumT, sumS float64
	for i := start; i < end; i++ {
		sumT += t[i+lag]
		sumS += s[i]
	}
	meanT := sumT / float64(count)
	meanS := sumS / float64(count)

	var num, denT, denS float64
	for i := start; i < end; i++ {
		dt := t[i+lag] - meanT
		ds := s[i] - meanS
		num += dt * ds
		denT += dt * dt
		denS += ds * ds
	}
	den := math.Sqrt(denT * denS)
	if den == 0 {
		return 0
	}
	return num / den
}
