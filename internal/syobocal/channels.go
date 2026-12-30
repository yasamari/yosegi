package syobocal

import (
	"slices"
	"time"
)

// ChannelMapper maps between Niconico Jikkyo IDs (e.g. "jk9") and Syobocal ChIDs (e.g. 19).
type ChannelMapper struct {
	jkToCh map[string][]int
	chToJk map[int]string
}

// DefaultChannelMap contains the verified mapping between Jikkyo IDs and Syobocal ChIDs.
// Primary ChIDs come first in each slice.
func DefaultChannelMap() map[string][]int {
	return map[string][]int{
		// Terrestrial (Kanto + Kansai)
		"jk1":  {1},       // NHK総合
		"jk2":  {2},       // NHK Eテレ
		"jk4":  {4},       // 日本テレビ
		"jk5":  {6},       // テレビ朝日
		"jk6":  {5},       // TBS
		"jk7":  {7},       // テレビ東京
		"jk8":  {3},       // フジテレビ
		"jk9":  {19},      // TOKYO MX (MX1; MX2=187 is separate programming)
		"jk10": {14},      // テレ玉
		"jk11": {8},       // tvk
		"jk12": {13},      // チバテレビ
		"jk13": {58},      // サンテレビ
		"jk14": {66},      // KBS京都

		// BS / CS
		"jk101": {9, 179},  // NHK BS (BS1=9, BSプレミアム/NHK BS=179)
		"jk103": {179},     // NHK BSプレミアム (historical)
		"jk141": {71},      // BS日テレ
		"jk151": {18},      // BS朝日
		"jk161": {16},      // BS-TBS
		"jk171": {15},      // BSテレ東
		"jk181": {17},      // BSフジ
		"jk191": {204, 12}, // WOWOWプライム
		"jk192": {97},      // WOWOWライブ
		"jk193": {76},      // WOWOWシネマ
		"jk200": {285},     // BS10
		"jk201": {286},     // BS10スターチャンネル
		"jk211": {128},     // BS11
		"jk222": {129},     // BS12 トゥエルビ
		"jk236": {197},     // BSアニマックス
		"jk252": {251},     // WOWOWプラス
		"jk260": {287, 271}, // J:COM BS (287) / 旧BS松竹東急 (271)
		"jk263": {273},     // BSJapanext (historical)
		"jk265": {272},     // BSよしもと
		"jk333": {20},      // AT-X
	}
}

var nhkBSReorgTime = time.Date(2023, 12, 1, 0, 0, 0, 0, JST)

func NewChannelMapper(overrides map[string][]int) *ChannelMapper {
	jkToCh := make(map[string][]int)
	for k, v := range DefaultChannelMap() {
		jkToCh[k] = slices.Clone(v)
	}
	for k, v := range overrides {
		jkToCh[k] = slices.Clone(v)
	}

	chToJk := make(map[int]string)
	// Populate reverse map deterministically: prefer jk101 over jk103 for ChID 179 by default
	// (Broadcast-time-aware resolution is handled in JikkyoIDForChID).
	for jk, chs := range jkToCh {
		for _, ch := range chs {
			if existing, ok := chToJk[ch]; !ok || (ch == 179 && jk == "jk101" && existing == "jk103") {
				chToJk[ch] = jk
			}
		}
	}
	// Ensure explicit overrides take precedence in reverse lookup.
	for jk, chs := range overrides {
		for _, ch := range chs {
			chToJk[ch] = jk
		}
	}

	return &ChannelMapper{
		jkToCh: jkToCh,
		chToJk: chToJk,
	}
}

// ChIDsForJikkyoID returns all Syobocal ChIDs mapped to a Jikkyo ID.
func (m *ChannelMapper) ChIDsForJikkyoID(jkID string) []int {
	return m.jkToCh[jkID]
}

// JikkyoIDForChID resolves a Syobocal ChID to its Jikkyo ID at the given broadcast start time.
func (m *ChannelMapper) JikkyoIDForChID(chID int, broadcastStart time.Time) (string, bool) {
	// Historical split: before 2023-12-01, ChID 179 (NHK BS Premium) was jk103; afterward merged into jk101.
	if chID == 179 && !broadcastStart.IsZero() && broadcastStart.Before(nhkBSReorgTime) {
		return "jk103", true
	}
	jk, ok := m.chToJk[chID]
	return jk, ok
}
