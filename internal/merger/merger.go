package merger

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/yasamari/yosegi/internal/align"
	"github.com/yasamari/yosegi/internal/config"
	"github.com/yasamari/yosegi/internal/jikkyo"
	"github.com/yasamari/yosegi/internal/recording"
	"github.com/yasamari/yosegi/internal/syobocal"
)

// SourceReport records details for a single merged source broadcast.
type SourceReport struct {
	PID          int          `json:"pid"`
	TID          int          `json:"tid"`
	ChID         int          `json:"ch_id"`
	JikkyoID     string       `json:"jk_id"`
	StartTime    string       `json:"start_time"`
	EndTime      string       `json:"end_time"`
	IsRerun      bool         `json:"is_rerun"`
	IsFirstRun   bool         `json:"is_first_run"`
	IsSameCour   bool         `json:"is_same_cour"`
	CacheHit     bool         `json:"cache_hit"`
	RawComments  int          `json:"raw_comments"`
	AddedCount   int          `json:"added_count"`
	Error        string       `json:"error,omitempty"`
	AlignReport  align.Report `json:"align"`
	FetchElapsed string       `json:"fetch_elapsed"`
}

// ProgramReport records merge diagnostics for one matched target program.
type ProgramReport struct {
	PID       int                  `json:"pid"`
	TID       int                  `json:"tid"`
	ChID      int                  `json:"ch_id"`
	Count     string               `json:"count"`
	SubTitle  string               `json:"subtitle,omitempty"`
	StartTime string               `json:"start_time"`
	EndTime   string               `json:"end_time"`
	IsRerun   bool                 `json:"is_rerun"`
	Chapter   *align.TargetChapter `json:"chapter,omitempty"`
	Sources   []SourceReport       `json:"sources"`
}

// MergeReport summarizes a full merge operation.
type MergeReport struct {
	RequestJikkyoID string          `json:"request_jk_id"`
	RequestStart    int64           `json:"request_start"`
	RequestEnd      int64           `json:"request_end"`
	BaseComments    int             `json:"base_comments"`
	BaseCacheHit    bool            `json:"base_cache_hit"`
	FinalComments   int             `json:"final_comments"`
	Passthrough     bool            `json:"passthrough"`
	PassthroughWhy  string          `json:"passthrough_reason,omitempty"`
	Programs        []ProgramReport `json:"programs,omitempty"`
	Elapsed         string          `json:"elapsed"`
}

// Result holds merged chats and diagnostics.
type Result struct {
	Chats  []jikkyo.Chat
	Report MergeReport
}

type Merger struct {
	cfg      config.Config
	jikkyo   *jikkyo.Client
	syobocal *syobocal.Client
	mapper   *syobocal.ChannelMapper
	recIndex *recording.Index
	logger   *slog.Logger
	nowFunc  func() time.Time
}

func New(cfg config.Config, jk *jikkyo.Client, sc *syobocal.Client, mapper *syobocal.ChannelMapper, logger *slog.Logger) *Merger {
	if logger == nil {
		logger = slog.Default()
	}
	return &Merger{
		cfg:      cfg,
		jikkyo:   jk,
		syobocal: sc,
		mapper:   mapper,
		logger:   logger,
		nowFunc:  time.Now,
	}
}

// SetRecordingIndex attaches a local recording chapter index used as an alignment reference
// when target broadcasts have sparse or zero comments.
func (m *Merger) SetRecordingIndex(idx *recording.Index) {
	m.recIndex = idx
}

// Merge fetches comments for jkID in [startUnix, endUnix] and merges aligned comments
// from other broadcasts of the same episode(s) discovered via Syobocal.
func (m *Merger) Merge(ctx context.Context, jkID string, startUnix, endUnix int64) (Result, error) {
	startedAt := time.Now()
	report := MergeReport{
		RequestJikkyoID: jkID,
		RequestStart:    startUnix,
		RequestEnd:      endUnix,
	}

	totalCtx := ctx
	var cancel context.CancelFunc
	if m.cfg.Merge.TotalTimeout.Duration > 0 {
		totalCtx, cancel = context.WithTimeout(ctx, m.cfg.Merge.TotalTimeout.Duration)
		defer cancel()
	}

	// Fetch target channel's base comments and Syobocal program metadata in parallel.
	var (
		baseChats    []jikkyo.Chat
		baseCacheHit bool
		baseErr      error

		targetProgs []syobocal.Program
		progErr     error
	)

	chIDs := m.mapper.ChIDsForJikkyoID(jkID)
	shouldLookup := m.cfg.Merge.Enabled && len(chIDs) > 0 && m.syobocal != nil

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		baseChats, baseCacheHit, baseErr = m.jikkyo.Fetch(totalCtx, jkID, startUnix, endUnix)
	}()

	if shouldLookup {
		wg.Add(1)
		go func() {
			defer wg.Done()
			targetProgs, progErr = m.syobocal.LookupByChannelAndRange(totalCtx, chIDs, startUnix, endUnix)
		}()
	}
	wg.Wait()

	if baseErr != nil {
		return Result{}, baseErr
	}

	report.BaseComments = len(baseChats)
	report.BaseCacheHit = baseCacheHit

	if !m.cfg.Merge.Enabled {
		report.Passthrough = true
		report.PassthroughWhy = "merge disabled"
		report.FinalComments = len(baseChats)
		report.Elapsed = time.Since(startedAt).String()
		return Result{Chats: baseChats, Report: report}, nil
	}
	if len(chIDs) == 0 {
		report.Passthrough = true
		report.PassthroughWhy = "channel not mapped in syobocal"
		report.FinalComments = len(baseChats)
		report.Elapsed = time.Since(startedAt).String()
		return Result{Chats: baseChats, Report: report}, nil
	}
	if progErr != nil {
		m.logger.Warn("syobocal lookup failed, falling back to passthrough", "jk_id", jkID, "error", progErr)
		report.Passthrough = true
		report.PassthroughWhy = fmt.Sprintf("syobocal lookup error: %v", progErr)
		report.FinalComments = len(baseChats)
		report.Elapsed = time.Since(startedAt).String()
		return Result{Chats: baseChats, Report: report}, nil
	}

	matchedProgs := m.selectTargetPrograms(targetProgs, startUnix, endUnix)
	if len(matchedProgs) == 0 {
		report.Passthrough = true
		report.PassthroughWhy = "no matching anime program found in syobocal"
		report.FinalComments = len(baseChats)
		report.Elapsed = time.Since(startedAt).String()
		return Result{Chats: baseChats, Report: report}, nil
	}

	// Collect aligned comments from other broadcasts for each matched program.
	var addedChats []jikkyo.Chat
	report.Programs = make([]ProgramReport, 0, len(matchedProgs))

	for _, tp := range matchedProgs {
		progReport := ProgramReport{
			PID:       tp.PID,
			TID:       tp.TID,
			ChID:      tp.ChID,
			Count:     tp.Count,
			SubTitle:  tp.SubTitle,
			StartTime: tp.StartTime.In(syobocal.JST).Format(time.RFC3339),
			EndTime:   tp.EndTime.In(syobocal.JST).Format(time.RFC3339),
			IsRerun:   tp.IsRerun(),
		}

		allEpProgs, err := m.syobocal.LookupByTitleAndCount(totalCtx, tp.TID, tp.Count)
		if err != nil {
			m.logger.Warn("syobocal episode lookup failed", "tid", tp.TID, "count", tp.Count, "error", err)
			report.Programs = append(report.Programs, progReport)
			continue
		}

		candidates := m.selectSourceBroadcasts(tp, jkID, allEpProgs)
		if len(candidates) == 0 {
			report.Programs = append(report.Programs, progReport)
			continue
		}

		// Slice base chats relevant to this target program (for template anchor detection)
		targetSlice := sliceByTimeRange(baseChats, tp.StartTime.Unix()-15, tp.EndTime.Unix()+15)
		durationSec := int64(tp.Duration().Seconds())

		// Look up local recording chapter markers if configured
		var targetChapter *align.TargetChapter
		if m.recIndex != nil && m.recIndex.Enabled() {
			if tl, ok := m.recIndex.FindChapter(jkID, startUnix, endUnix, tp.StartTime.Unix()); ok {
				targetChapter = &align.TargetChapter{
					ChapterPath:  tl.ChapterPath,
					PartStarts:   tl.PartStarts,
					Song90Starts: tl.Song90Starts,
				}
				progReport.Chapter = targetChapter
			}
		}

		// Fetch all candidate broadcasts in parallel
		type fetchOutcome struct {
			idx      int
			cand     sourceCandidate
			chats    []jikkyo.Chat
			cacheHit bool
			err      error
			elapsed  time.Duration
		}

		outcomes := make([]fetchOutcome, len(candidates))
		var srcWG sync.WaitGroup
		for i, cand := range candidates {
			srcWG.Add(1)
			go func(idx int, c sourceCandidate) {
				defer srcWG.Done()
				t0 := time.Now()
				// Fetch slight margin around program start/end so opening/ending comments aren't clipped
				srcStart := c.prog.StartTime.Unix() - 15
				srcEnd := c.prog.EndTime.Unix() + 15
				chats, hit, ferr := m.jikkyo.Fetch(totalCtx, c.jkID, srcStart, srcEnd)
				outcomes[idx] = fetchOutcome{
					idx:      idx,
					cand:     c,
					chats:    chats,
					cacheHit: hit,
					err:      ferr,
					elapsed:  time.Since(t0),
				}
			}(i, cand)
		}
		srcWG.Wait()

		// Same-channel relay fallback: if target has very few comments and no local chapter,
		// use the richest fetched broadcast from the *same* channel (e.g. first-run of BS NTV)
		// as a proxy timing reference for aligning other channels (e.g. TOKYO MX).
		var relayOutcome *fetchOutcome
		if targetChapter == nil && len(targetSlice) < 100 {
			for i := range outcomes {
				o := &outcomes[i]
				if o.err == nil && o.cand.jkID == jkID && len(o.chats) > len(targetSlice) {
					if relayOutcome == nil || len(o.chats) > len(relayOutcome.chats) {
						relayOutcome = o
					}
				}
			}
		}

		for _, out := range outcomes {
			sr := SourceReport{
				PID:          out.cand.prog.PID,
				TID:          out.cand.prog.TID,
				ChID:         out.cand.prog.ChID,
				JikkyoID:     out.cand.jkID,
				StartTime:    out.cand.prog.StartTime.In(syobocal.JST).Format(time.RFC3339),
				EndTime:      out.cand.prog.EndTime.In(syobocal.JST).Format(time.RFC3339),
				IsRerun:      out.cand.prog.IsRerun(),
				IsFirstRun:   out.cand.isFirstRun,
				IsSameCour:   out.cand.isSameCour,
				CacheHit:     out.cacheHit,
				RawComments:  len(out.chats),
				FetchElapsed: out.elapsed.String(),
			}
			if out.err != nil {
				sr.Error = out.err.Error()
				m.logger.Warn("failed to fetch source broadcast", "jk_id", out.cand.jkID, "pid", out.cand.prog.PID, "error", out.err)
				progReport.Sources = append(progReport.Sources, sr)
				continue
			}

			aligned, alignRep := align.AlignCommentsWithOptions(
				targetSlice,
				tp.StartTime.Unix(),
				out.chats,
				out.cand.prog.StartTime.Unix(),
				durationSec,
				m.cfg.Align,
				align.Options{TargetChapter: targetChapter},
			)

			// If direct alignment fell back to "simple" and a richer same-channel relay broadcast
			// exists, align this different-channel source against the same-channel relay and shift
			// onto target's timeline.
			if alignRep.Method == "simple" && relayOutcome != nil && out.cand.jkID != jkID {
				relayAligned, relayRep := align.AlignComments(
					relayOutcome.chats,
					relayOutcome.cand.prog.StartTime.Unix(),
					out.chats,
					out.cand.prog.StartTime.Unix(),
					durationSec,
					m.cfg.Align,
				)
				if relayRep.Method != "simple" && relayRep.Method != "disabled" {
					relayToTargetDeltaMicros := (tp.StartTime.Unix() - relayOutcome.cand.prog.StartTime.Unix()) * 1_000_000
					shifted := make([]jikkyo.Chat, len(relayAligned))
					for i, c := range relayAligned {
						shifted[i] = c.Shifted(relayToTargetDeltaMicros)
					}
					relayRep.Method = "relay:" + relayRep.Method
					aligned = shifted
					alignRep = relayRep
				}
			}

			sr.AlignReport = alignRep

			// Keep only comments that land inside the requested [startUnix, endUnix] window
			inRange := sliceByTimeRange(aligned, startUnix, endUnix)
			sr.AddedCount = len(inRange)
			addedChats = append(addedChats, inRange...)
			progReport.Sources = append(progReport.Sources, sr)
		}

		report.Programs = append(report.Programs, progReport)
	}

	merged := combineAndDedupe(baseChats, addedChats, m.cfg.Merge.MaxTotalComments)
	report.FinalComments = len(merged)
	report.Elapsed = time.Since(startedAt).String()
	return Result{Chats: merged, Report: report}, nil
}

type sourceCandidate struct {
	prog       syobocal.Program
	jkID       string
	isFirstRun bool
	isSameCour bool
	prioIdx    int
}

func (m *Merger) selectTargetPrograms(progs []syobocal.Program, startUnix, endUnix int64) []syobocal.Program {
	minRatio := m.cfg.Merge.MinProgramOverlapRatio
	var matched []syobocal.Program
	for _, p := range progs {
		if p.Count == "" || p.Duration() <= 0 {
			continue
		}
		ov := p.OverlapSeconds(startUnix, endUnix)
		ratio := float64(ov) / p.Duration().Seconds()
		if ratio >= minRatio {
			matched = append(matched, p)
		}
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].StartTime.Equal(matched[j].StartTime) {
			return matched[i].OverlapSeconds(startUnix, endUnix) > matched[j].OverlapSeconds(startUnix, endUnix)
		}
		return matched[i].StartTime.Before(matched[j].StartTime)
	})

	// If multiple ChIDs mapped to the same jkID overlap identically, keep the highest-overlap one per slot.
	var deduped []syobocal.Program
	for _, p := range matched {
		if len(deduped) > 0 {
			prev := deduped[len(deduped)-1]
			if p.OverlapSeconds(prev.StartTime.Unix(), prev.EndTime.Unix()) > int64(min(p.Duration(), prev.Duration()).Seconds()/2) {
				if p.OverlapSeconds(startUnix, endUnix) > prev.OverlapSeconds(startUnix, endUnix) {
					deduped[len(deduped)-1] = p
				}
				continue
			}
		}
		deduped = append(deduped, p)
	}
	return deduped
}

func (m *Merger) selectSourceBroadcasts(target syobocal.Program, targetJkID string, allProgs []syobocal.Program) []sourceCandidate {
	now := m.nowFunc()
	window := time.Duration(m.cfg.Merge.SameCourWindowDays) * 24 * time.Hour
	targetDur := target.Duration().Seconds()

	excludeSet := make(map[string]struct{}, len(m.cfg.Merge.ExcludeChannels))
	for _, ch := range m.cfg.Merge.ExcludeChannels {
		excludeSet[ch] = struct{}{}
	}
	includeSet := make(map[string]struct{}, len(m.cfg.Merge.IncludeChannels))
	for _, ch := range m.cfg.Merge.IncludeChannels {
		includeSet[ch] = struct{}{}
	}
	prioMap := make(map[string]int, len(m.cfg.Merge.ChannelPriority))
	for i, ch := range m.cfg.Merge.ChannelPriority {
		prioMap[ch] = i
	}

	// Find earliest non-rerun broadcast (or earliest overall if all are flagged rerun) to anchor "first run".
	var earliestNonRerun, earliestAny time.Time
	for _, p := range allProgs {
		if p.EndTime.After(now) {
			continue
		}
		if earliestAny.IsZero() || p.StartTime.Before(earliestAny) {
			earliestAny = p.StartTime
		}
		if !p.IsRerun() && (earliestNonRerun.IsZero() || p.StartTime.Before(earliestNonRerun)) {
			earliestNonRerun = p.StartTime
		}
	}
	firstRunAnchor := earliestNonRerun
	if firstRunAnchor.IsZero() {
		firstRunAnchor = earliestAny
	}

	var cands []sourceCandidate
	seenSlot := make(map[string]struct{})
	seenSlot[fmt.Sprintf("%s:%d", targetJkID, target.StartTime.Unix())] = struct{}{}

	for _, p := range allProgs {
		if p.PID == target.PID {
			continue
		}
		// Skip future or still-airing broadcasts
		if p.EndTime.After(now) {
			continue
		}
		// Skip broadcasts with very different runtime (e.g. 60-min special vs 30-min episode)
		if targetDur > 0 && p.Duration() > 0 {
			ratio := p.Duration().Seconds() / targetDur
			if ratio < 0.7 || ratio > 1.35 {
				continue
			}
		}

		jkID, ok := m.mapper.JikkyoIDForChID(p.ChID, p.StartTime)
		if !ok {
			continue
		}
		if _, excluded := excludeSet[jkID]; excluded {
			continue
		}
		if len(includeSet) > 0 {
			if _, included := includeSet[jkID]; !included {
				continue
			}
		}

		// Avoid picking the exact same channel & nearly identical timestamp as target
		if jkID == targetJkID && absDuration(p.StartTime.Sub(target.StartTime)) < 2*time.Hour {
			continue
		}
		slotKey := fmt.Sprintf("%s:%d", jkID, p.StartTime.Unix())
		if _, dup := seenSlot[slotKey]; dup {
			continue
		}
		seenSlot[slotKey] = struct{}{}

		isSameCour := absDuration(p.StartTime.Sub(target.StartTime)) <= window
		isFirstRun := !firstRunAnchor.IsZero() && p.StartTime.Sub(firstRunAnchor) >= -24*time.Hour && p.StartTime.Sub(firstRunAnchor) <= window

		switch m.cfg.Merge.BroadcastScope {
		case "same_cour":
			if !isSameCour {
				continue
			}
		case "include_first_run":
			if !isSameCour && !isFirstRun {
				continue
			}
		case "all":
			// keep all
		}

		prio := len(prioMap) + 100
		if idx, ok := prioMap[jkID]; ok {
			prio = idx
		}

		cands = append(cands, sourceCandidate{
			prog:       p,
			jkID:       jkID,
			isFirstRun: isFirstRun,
			isSameCour: isSameCour,
			prioIdx:    prio,
		})
	}

	// Rank candidates:
	// 1) Non-rerun first-run broadcasts (typically highest comment volume) & same-cour broadcasts
	// 2) Channel priority (MX, BS11, TX, TBS, CX, NTV, EX, ...)
	// 3) Earlier broadcast time
	sort.Slice(cands, func(i, j int) bool {
		si := candidateRank(cands[i])
		sj := candidateRank(cands[j])
		if si != sj {
			return si < sj
		}
		if cands[i].prioIdx != cands[j].prioIdx {
			return cands[i].prioIdx < cands[j].prioIdx
		}
		return cands[i].prog.StartTime.Before(cands[j].prog.StartTime)
	})

	if m.cfg.Merge.MaxSourceBroadcasts > 0 && len(cands) > m.cfg.Merge.MaxSourceBroadcasts {
		cands = cands[:m.cfg.Merge.MaxSourceBroadcasts]
	}
	return cands
}

// officialJikkyoChannels are channels with official Niconico Jikkyo rooms (typically highest comment volume).
var officialJikkyoChannels = map[string]bool{
	"jk1": true, "jk2": true, "jk4": true, "jk5": true,
	"jk6": true, "jk7": true, "jk8": true, "jk9": true,
	"jk101": true, "jk211": true,
}

func candidateRank(c sourceCandidate) int {
	// Lower is better.
	// Prioritize official Niconico Jikkyo channels (MX, BS11, Kanto key stations, NHK)
	// before NX-Jikkyo-only regional/BS channels which frequently have zero comments.
	official := officialJikkyoChannels[c.jkID]
	switch {
	case official && c.isFirstRun && !c.prog.IsRerun():
		return 0
	case official && c.isSameCour:
		return 1
	case !official && c.isFirstRun && !c.prog.IsRerun():
		return 2
	case !official && c.isSameCour:
		return 3
	case official && c.isFirstRun:
		return 4
	case c.isFirstRun:
		return 5
	default:
		return 6
	}
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

func sliceByTimeRange(chats []jikkyo.Chat, startUnix, endUnix int64) []jikkyo.Chat {
	startMicros := startUnix * 1_000_000
	endMicros := endUnix * 1_000_000
	out := make([]jikkyo.Chat, 0, len(chats))
	for _, c := range chats {
		ts, ok := c.TimestampMicros()
		if !ok {
			continue
		}
		if ts >= startMicros && ts <= endMicros {
			out = append(out, c)
		}
	}
	return out
}

func combineAndDedupe(base, added []jikkyo.Chat, maxTotal int) []jikkyo.Chat {
	type dedupeKey struct {
		thread  string
		no      string
		date    string
		userID  string
		content string
	}
	seen := make(map[dedupeKey]struct{}, len(base)+len(added))

	cleanBase := make([]jikkyo.Chat, 0, len(base))
	for _, c := range base {
		k := dedupeKey{c.Thread, c.No, c.Date, c.UserID, c.Content}
		if _, exists := seen[k]; exists {
			continue
		}
		seen[k] = struct{}{}
		cleanBase = append(cleanBase, c)
	}

	cleanAdded := make([]jikkyo.Chat, 0, len(added))
	for _, c := range added {
		k := dedupeKey{c.Thread, c.No, c.Date, c.UserID, c.Content}
		if _, exists := seen[k]; exists {
			continue
		}
		seen[k] = struct{}{}
		cleanAdded = append(cleanAdded, c)
	}

	// Optional uniform downsampling of added comments if total exceeds maxTotal
	if maxTotal > 0 && len(cleanBase)+len(cleanAdded) > maxTotal {
		jikkyo.SortChats(cleanAdded)
		budget := maxTotal - len(cleanBase)
		if budget <= 0 {
			cleanAdded = nil
		} else if budget < len(cleanAdded) {
			cleanAdded = uniformSample(cleanAdded, budget)
		}
	}

	out := slices.Concat(cleanBase, cleanAdded)
	jikkyo.SortChats(out)
	return out
}

func uniformSample(items []jikkyo.Chat, limit int) []jikkyo.Chat {
	if limit >= len(items) {
		return items
	}
	if limit <= 0 {
		return nil
	}
	out := make([]jikkyo.Chat, 0, limit)
	step := float64(len(items)) / float64(limit)
	for i := range limit {
		idx := int(math.Floor(float64(i) * step))
		if idx >= len(items) {
			idx = len(items) - 1
		}
		out = append(out, items[idx])
	}
	return out
}
