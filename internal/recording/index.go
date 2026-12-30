package recording

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yasamari/yosegi/internal/syobocal"
)

// TimeRange represents a half-open interval [StartSec, EndSec) relative to target program start.
type TimeRange struct {
	StartSec float64 `json:"start_sec"`
	EndSec   float64 `json:"end_sec"`
}

// ChapterTimeline holds extracted structural markers from a recording's .chapter.txt file,
// expressed in seconds relative to the Syobocal target program start time.
type ChapterTimeline struct {
	ChapterPath  string      `json:"chapter_path"`
	PartStarts   []float64   `json:"part_starts,omitempty"`
	Song90Starts []float64   `json:"song90_starts,omitempty"`
	CMSections   []TimeRange `json:"cm_sections,omitempty"`
}

type programMeta struct {
	programPath string
	chapterPath string
	modTime     time.Time
	jkID        string
	startUnix   int64
	endUnix     int64
}

// Index scans configured recording directories for EDCB .program.txt + Amatsukaze .chapter.txt pairs
// and resolves chapters matching incoming (jkID, startUnix, endUnix) requests.
type Index struct {
	dirs           []string
	rescanInterval time.Duration
	channelDB      *ChannelDB

	mu         sync.Mutex
	lastScanAt time.Time
	byProgPath map[string]programMeta
	byJikkyoID map[string][]programMeta
}

func NewIndex(dirs []string, rescanInterval time.Duration) *Index {
	if rescanInterval <= 0 {
		rescanInterval = 60 * time.Second
	}
	cleaned := make([]string, 0, len(dirs))
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d != "" {
			cleaned = append(cleaned, d)
		}
	}
	return &Index{
		dirs:           cleaned,
		rescanInterval: rescanInterval,
		channelDB:      DefaultChannelDB(),
		byProgPath:     make(map[string]programMeta),
		byJikkyoID:     make(map[string][]programMeta),
	}
}

func (idx *Index) Enabled() bool {
	return idx != nil && len(idx.dirs) > 0
}

// FindChapter locates the recording matching (jkID, reqStartUnix, reqEndUnix) and parses its
// .chapter.txt relative to targetProgStartUnix.
func (idx *Index) FindChapter(jkID string, reqStartUnix, reqEndUnix, targetProgStartUnix int64) (*ChapterTimeline, bool) {
	if !idx.Enabled() {
		return nil, false
	}

	idx.refreshIfNeeded()

	idx.mu.Lock()
	cands := idx.byJikkyoID[jkID]
	var best programMeta
	bestOverlap := int64(0)
	for _, m := range cands {
		if m.chapterPath == "" {
			continue
		}
		ov := overlapSeconds(m.startUnix, m.endUnix, reqStartUnix, reqEndUnix)
		if ov <= 0 {
			continue
		}
		dur := m.endUnix - m.startUnix
		if dur <= 0 {
			continue
		}
		if float64(ov)/float64(dur) < 0.5 {
			continue
		}
		if ov > bestOverlap {
			bestOverlap = ov
			best = m
		}
	}
	idx.mu.Unlock()

	if bestOverlap == 0 || best.chapterPath == "" {
		return nil, false
	}

	tl, err := ParseChapterFile(best.chapterPath, reqStartUnix, targetProgStartUnix)
	if err != nil {
		return nil, false
	}
	return tl, true
}

func (idx *Index) refreshIfNeeded() {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	if !idx.lastScanAt.IsZero() && time.Since(idx.lastScanAt) < idx.rescanInterval {
		return
	}
	idx.scanLocked()
	idx.lastScanAt = time.Now()
}

func (idx *Index) scanLocked() {
	seen := make(map[string]struct{}, len(idx.byProgPath))
	changed := false

	for _, dir := range idx.dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		// Build filename lookup set for O(1) chapter file pairing without extra stat calls.
		fileSet := make(map[string]struct{}, len(entries))
		for _, e := range entries {
			if !e.IsDir() {
				fileSet[e.Name()] = struct{}{}
			}
		}

		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !strings.HasSuffix(name, ".program.txt") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			seen[fullPath] = struct{}{}

			chapterName := findMatchingChapterName(name, fileSet)
			chapterPath := ""
			if chapterName != "" {
				chapterPath = filepath.Join(dir, chapterName)
			}

			info, err := e.Info()
			if err != nil {
				continue
			}
			modTime := info.ModTime()

			if prev, ok := idx.byProgPath[fullPath]; ok && prev.modTime.Equal(modTime) && prev.chapterPath == chapterPath {
				continue
			}

			jkID, startUnix, endUnix, err := parseProgramTxt(fullPath, idx.channelDB)
			if err != nil {
				// Store negative cache entry so broken/non-mapped files aren't reparsed every scan.
				idx.byProgPath[fullPath] = programMeta{
					programPath: fullPath,
					chapterPath: chapterPath,
					modTime:     modTime,
				}
				changed = true
				continue
			}

			idx.byProgPath[fullPath] = programMeta{
				programPath: fullPath,
				chapterPath: chapterPath,
				modTime:     modTime,
				jkID:        jkID,
				startUnix:   startUnix,
				endUnix:     endUnix,
			}
			changed = true
		}
	}

	for path := range idx.byProgPath {
		if _, ok := seen[path]; !ok {
			delete(idx.byProgPath, path)
			changed = true
		}
	}

	if changed || len(idx.byJikkyoID) == 0 {
		rebuilt := make(map[string][]programMeta)
		for _, m := range idx.byProgPath {
			if m.jkID == "" || m.chapterPath == "" {
				continue
			}
			rebuilt[m.jkID] = append(rebuilt[m.jkID], m)
		}
		idx.byJikkyoID = rebuilt
	}
}

func findMatchingChapterName(programName string, fileSet map[string]struct{}) string {
	base := strings.TrimSuffix(programName, ".program.txt")
	stem := strings.TrimSuffix(base, ".ts")

	candidates := []string{
		stem + ".hevc.chapter.txt",
		stem + ".av1.chapter.txt",
		stem + ".h264.chapter.txt",
		stem + ".chapter.txt",
		base + ".chapter.txt",
	}
	for _, cand := range candidates {
		if _, ok := fileSet[cand]; ok {
			return cand
		}
	}
	return ""
}

var (
	// Example: 2026/04/10(金) 00:00～00:30
	progDateRe = regexp.MustCompile(`(\d{4})/(\d{1,2})/(\d{1,2})\([^)]*\)\s*(\d{1,2}):(\d{2})\s*[～~\-－]\s*(\d{1,2}):(\d{2})`)
	origNIDRe  = regexp.MustCompile(`OriginalNetworkID\s*:\s*(\d+)`)
	serviceIDRe = regexp.MustCompile(`ServiceID\s*:\s*(\d+)`)
)

func parseProgramTxt(path string, db *ChannelDB) (jkID string, startUnix, endUnix int64, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", 0, 0, err
	}
	text := strings.TrimPrefix(string(raw), "\ufeff")

	// Parse broadcast date/time from the first non-empty line.
	firstLine := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			firstLine = line
			break
		}
	}
	m := progDateRe.FindStringSubmatch(firstLine)
	if m == nil {
		return "", 0, 0, fmt.Errorf("cannot parse date line %q", firstLine)
	}
	year, _ := strconv.Atoi(m[1])
	month, _ := strconv.Atoi(m[2])
	day, _ := strconv.Atoi(m[3])
	sh, _ := strconv.Atoi(m[4])
	sm, _ := strconv.Atoi(m[5])
	eh, _ := strconv.Atoi(m[6])
	em, _ := strconv.Atoi(m[7])

	start := time.Date(year, time.Month(month), day, sh, sm, 0, 0, syobocal.JST)
	end := time.Date(year, time.Month(month), day, eh, em, 0, 0, syobocal.JST)
	if !end.After(start) {
		end = end.Add(24 * time.Hour)
	}

	nidMatch := origNIDRe.FindStringSubmatch(text)
	sidMatch := serviceIDRe.FindStringSubmatch(text)
	if nidMatch == nil || sidMatch == nil {
		return "", 0, 0, fmt.Errorf("missing OriginalNetworkID/ServiceID")
	}
	nid, _ := strconv.Atoi(nidMatch[1])
	sid, _ := strconv.Atoi(sidMatch[1])

	jk, ok := db.ResolveJikkyoID(nid, sid)
	if !ok {
		return "", 0, 0, fmt.Errorf("unmapped channel nid=%d sid=%d", nid, sid)
	}
	return jk, start.Unix(), end.Unix(), nil
}

type rawChapter struct {
	num      int
	startSec float64
	name     string
}

var (
	chapTimeRe = regexp.MustCompile(`^CHAPTER(\d+)=(\d{2}):(\d{2}):(\d{2})\.(\d{3})$`)
	chapNameRe = regexp.MustCompile(`^CHAPTER(\d+)NAME=(.*)$`)
)

// ParseChapterFile parses an OGM-style .chapter.txt file (e.g. generated by Amatsukaze)
// and returns timeline markers relative to targetProgStartUnix.
func ParseChapterFile(path string, reqStartUnix, targetProgStartUnix int64) (*ChapterTimeline, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseChapterBytes(path, raw, reqStartUnix, targetProgStartUnix)
}

func ParseChapterBytes(path string, raw []byte, reqStartUnix, targetProgStartUnix int64) (*ChapterTimeline, error) {
	text := strings.TrimPrefix(string(raw), "\ufeff")
	byNum := make(map[int]*rawChapter)

	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if m := chapTimeRe.FindStringSubmatch(line); m != nil {
			num, _ := strconv.Atoi(m[1])
			hh, _ := strconv.Atoi(m[2])
			mm, _ := strconv.Atoi(m[3])
			ss, _ := strconv.Atoi(m[4])
			ms, _ := strconv.Atoi(m[5])
			sec := float64(hh*3600+mm*60+ss) + float64(ms)/1000.0
			ch, ok := byNum[num]
			if !ok {
				ch = &rawChapter{num: num}
				byNum[num] = ch
			}
			ch.startSec = sec
		} else if m := chapNameRe.FindStringSubmatch(line); m != nil {
			num, _ := strconv.Atoi(m[1])
			ch, ok := byNum[num]
			if !ok {
				ch = &rawChapter{num: num}
				byNum[num] = ch
			}
			ch.name = strings.TrimSpace(m[2])
		}
	}

	if len(byNum) == 0 {
		return nil, fmt.Errorf("no chapters found in %s", path)
	}

	chapters := make([]rawChapter, 0, len(byNum))
	for _, ch := range byNum {
		chapters = append(chapters, *ch)
	}
	sort.Slice(chapters, func(i, j int) bool {
		if chapters[i].startSec != chapters[j].startSec {
			return chapters[i].startSec < chapters[j].startSec
		}
		return chapters[i].num < chapters[j].num
	})

	// Convert chapter offsets (seconds from recording start) into seconds relative to targetProgStartUnix.
	// KonomiTV passes recording_start_time as starttime, which matches the file start (e.g. -6s margin).
	// If a caller passes exact EPG start (reqStartUnix == targetProgStartUnix) and CHAPTER01 is a short
	// leading pre-margin "CM?" chapter (<15s), subtract that pre-margin automatically.
	baseOffset := float64(reqStartUnix - targetProgStartUnix)
	if reqStartUnix == targetProgStartUnix && len(chapters) >= 2 &&
		strings.EqualFold(chapters[0].name, "CM?") && chapters[0].startSec < 1.0 &&
		chapters[1].startSec >= 1.0 && chapters[1].startSec <= 15.0 {
		baseOffset = -chapters[1].startSec
	}

	tl := &ChapterTimeline{ChapterPath: path}
	prevWasCM := true
	prevWasSong90 := false
	for i, ch := range chapters {
		relStart := baseOffset + ch.startSec
		isCM := isCMChapterName(ch.name)
		upper := strings.ToUpper(strings.TrimSpace(ch.name))
		isSong90 := strings.Contains(upper, "90SEC")
		isShortSponsor := strings.HasSuffix(upper, "10SEC") || strings.HasSuffix(upper, "15SEC")

		if isCM {
			if i+1 < len(chapters) {
				relEnd := baseOffset + chapters[i+1].startSec
				if relEnd > relStart {
					tl.CMSections = append(tl.CMSections, TimeRange{StartSec: relStart, EndSec: relEnd})
				}
			}
			prevWasCM = true
			prevWasSong90 = false
			continue
		}

		// Transition from CM (or start of file) into main content marks a part boundary (avant / A / B / C...),
		// and a main chapter immediately after a 90s OP (without an intervening CM) also marks A-part start.
		if prevWasCM || (prevWasSong90 && !isShortSponsor && !isSong90) {
			tl.PartStarts = append(tl.PartStarts, relStart)
		}
		if isSong90 {
			tl.Song90Starts = append(tl.Song90Starts, relStart)
		}
		prevWasCM = false
		prevWasSong90 = isSong90
	}

	if len(tl.PartStarts) == 0 && len(tl.Song90Starts) == 0 {
		return nil, fmt.Errorf("no usable content chapters in %s", path)
	}
	return tl, nil
}

func isCMChapterName(name string) bool {
	upper := strings.ToUpper(strings.TrimSpace(name))
	return upper == "CM" || upper == "CM?" || strings.HasPrefix(upper, "CM ")
}

func overlapSeconds(aStart, aEnd, bStart, bEnd int64) int64 {
	s := max(aStart, bStart)
	e := min(aEnd, bEnd)
	if e <= s {
		return 0
	}
	return e - s
}
