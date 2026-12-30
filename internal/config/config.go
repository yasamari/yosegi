package config

import (
	"fmt"
	"os"
	"time"

	"github.com/BurntSushi/toml"
)

// Duration is a time.Duration that unmarshals from TOML strings like "30s", "24h".
type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalText(text []byte) error {
	parsed, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", string(text), err)
	}
	d.Duration = parsed
	return nil
}

func (d Duration) MarshalText() ([]byte, error) {
	return []byte(d.Duration.String()), nil
}

type Config struct {
	Server    ServerConfig    `toml:"server"`
	Upstream  UpstreamConfig  `toml:"upstream"`
	Syobocal  SyobocalConfig  `toml:"syobocal"`
	Recording RecordingConfig `toml:"recording"`
	Cache     CacheConfig     `toml:"cache"`
	Merge     MergeConfig     `toml:"merge"`
	Align     AlignConfig     `toml:"align"`
}

type RecordingConfig struct {
	Dirs           []string `toml:"dirs"`
	RescanInterval Duration `toml:"rescan_interval"`
}

type ServerConfig struct {
	ListenAddress       string   `toml:"listen_address"`
	ReadTimeout         Duration `toml:"read_timeout"`
	WriteTimeout        Duration `toml:"write_timeout"`
	EnableDebugEndpoint bool     `toml:"enable_debug_endpoint"`
	LogLevel            string   `toml:"log_level"`
}

type UpstreamConfig struct {
	BaseURL        string   `toml:"base_url"`
	UserAgent      string   `toml:"user_agent"`
	RequestTimeout Duration `toml:"request_timeout"`
	MaxConcurrency int      `toml:"max_concurrency"`
}

type SyobocalConfig struct {
	BaseURL             string           `toml:"base_url"`
	UserAgent           string           `toml:"user_agent"`
	RequestTimeout      Duration         `toml:"request_timeout"`
	ChannelMapOverrides map[string][]int `toml:"channel_map_overrides"`
}

type CacheConfig struct {
	Path                 string   `toml:"path"`
	MaxSizeMB            int      `toml:"max_size_mb"`
	ChLookupTTL          Duration `toml:"ch_lookup_ttl"`
	ProgLookupRecentTTL  Duration `toml:"prog_lookup_recent_ttl"`
	ProgLookupArchiveTTL Duration `toml:"prog_lookup_archive_ttl"`
	KakologRecentTTL     Duration `toml:"kakolog_recent_ttl"`
	KakologArchiveTTL    Duration `toml:"kakolog_archive_ttl"`
	ArchiveAgeThreshold  Duration `toml:"archive_age_threshold"`
}

type MergeConfig struct {
	Enabled                bool     `toml:"enabled"`
	TotalTimeout           Duration `toml:"total_timeout"`
	BroadcastScope         string   `toml:"broadcast_scope"` // "same_cour" | "include_first_run" | "all"
	SameCourWindowDays     int      `toml:"same_cour_window_days"`
	MinProgramOverlapRatio float64  `toml:"min_program_overlap_ratio"`
	MaxSourceBroadcasts    int      `toml:"max_source_broadcasts"`
	MaxTotalComments       int      `toml:"max_total_comments"`
	ExcludeChannels        []string `toml:"exclude_channels"`
	IncludeChannels        []string `toml:"include_channels"`
	ChannelPriority        []string `toml:"channel_priority"`
}

type AlignConfig struct {
	Enabled                   bool    `toml:"enabled"`
	MaxShiftSeconds           int     `toml:"max_shift_seconds"`
	MaxPartDeltaSeconds       int     `toml:"max_part_delta_seconds"`
	WindowSeconds             int     `toml:"window_seconds"`
	MinClusterComments        int     `toml:"min_cluster_comments"`
	ChapterReactionLagSeconds float64 `toml:"chapter_reaction_lag_seconds"`
	EnableXCorrFallback       bool    `toml:"enable_xcorr_fallback"`
	MinXCorrScore             float64 `toml:"min_xcorr_score"`
	ClipOverlapCM             bool    `toml:"clip_overlap_cm"`
}

func Default() Config {
	return Config{
		Server: ServerConfig{
			ListenAddress:       "127.0.0.1:8080",
			ReadTimeout:         Duration{15 * time.Second},
			WriteTimeout:        Duration{35 * time.Second},
			EnableDebugEndpoint: false,
			LogLevel:            "info",
		},
		Upstream: UpstreamConfig{
			BaseURL:        "https://jikkyo.tsukumijima.net",
			UserAgent:      "yosegi/0.1 (+https://github.com/yasamari/yosegi)",
			RequestTimeout: Duration{12 * time.Second},
			MaxConcurrency: 3,
		},
		Syobocal: SyobocalConfig{
			BaseURL:             "https://cal.syoboi.jp",
			UserAgent:           "yosegi/0.1 (+https://github.com/yasamari/yosegi)",
			RequestTimeout:      Duration{6 * time.Second},
			ChannelMapOverrides: map[string][]int{},
		},
		Recording: RecordingConfig{
			Dirs:           nil,
			RescanInterval: Duration{60 * time.Second},
		},
		Cache: CacheConfig{
			Path:                 "./cache/yosegi.bolt",
			MaxSizeMB:            512,
			ChLookupTTL:          Duration{24 * time.Hour},
			ProgLookupRecentTTL:  Duration{30 * time.Minute},
			ProgLookupArchiveTTL: Duration{7 * 24 * time.Hour},
			KakologRecentTTL:     Duration{10 * time.Minute},
			KakologArchiveTTL:    Duration{30 * 24 * time.Hour},
			ArchiveAgeThreshold:  Duration{24 * time.Hour},
		},
		Merge: MergeConfig{
			Enabled:                true,
			TotalTimeout:           Duration{22 * time.Second},
			BroadcastScope:         "include_first_run",
			SameCourWindowDays:     14,
			MinProgramOverlapRatio: 0.5,
			MaxSourceBroadcasts:    4,
			MaxTotalComments:       0,
			// Exclude paid channels by default (often ad-free or different pacing)
			ExcludeChannels: []string{
				"jk191", // WOWOW PRIME
				"jk192", // WOWOW LIVE
				"jk193", // WOWOW CINEMA
				"jk201", // BS10スターチャンネル
				"jk236", // BSアニマックス
				"jk252", // WOWOW PLUS
				"jk333", // AT-X
			},
			IncludeChannels: nil,
			ChannelPriority: []string{
				"jk9",   // TOKYO MX
				"jk211", // BS11
				"jk7",   // テレビ東京
				"jk6",   // TBS
				"jk8",   // フジテレビ
				"jk4",   // 日本テレビ
				"jk5",   // テレビ朝日
				"jk1",   // NHK総合
				"jk2",   // NHK Eテレ
				"jk13",  // サンテレビ
				"jk14",  // KBS京都
				"jk11",  // tvk
				"jk10",  // テレ玉
				"jk12",  // チバテレビ
				"jk141", // BS日テレ
				"jk151", // BS朝日
				"jk161", // BS-TBS
				"jk171", // BSテレ東
				"jk181", // BSフジ
				"jk222", // BS12 トゥエルビ
				"jk101", // NHK BS
				"jk103", // NHK BSプレミアム
				"jk200", // BS10
				"jk260", // BS松竹東急 / J:COM BS
				"jk263", // BSJapanext
				"jk265", // BSよしもと
			},
		},
		Align: AlignConfig{
			Enabled:                   true,
			MaxShiftSeconds:           180,
			MaxPartDeltaSeconds:       180,
			WindowSeconds:             6,
			MinClusterComments:        2,
			ChapterReactionLagSeconds: 4.5,
			EnableXCorrFallback:       true,
			MinXCorrScore:             0.35,
			ClipOverlapCM:             true,
		},
	}
}

func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, cfg.Validate()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config %q: %w", path, err)
	}
	if _, err := toml.Decode(string(raw), &cfg); err != nil {
		return cfg, fmt.Errorf("parse config %q: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (c *Config) Validate() error {
	switch c.Merge.BroadcastScope {
	case "same_cour", "include_first_run", "all":
	default:
		return fmt.Errorf("invalid merge.broadcast_scope %q (must be same_cour, include_first_run, or all)", c.Merge.BroadcastScope)
	}
	if c.Upstream.MaxConcurrency < 1 {
		c.Upstream.MaxConcurrency = 1
	}
	if c.Merge.MinProgramOverlapRatio <= 0 || c.Merge.MinProgramOverlapRatio > 1 {
		c.Merge.MinProgramOverlapRatio = 0.5
	}
	if c.Merge.SameCourWindowDays < 1 {
		c.Merge.SameCourWindowDays = 14
	}
	if c.Align.WindowSeconds < 1 {
		c.Align.WindowSeconds = 6
	}
	if c.Align.MaxShiftSeconds < 1 {
		c.Align.MaxShiftSeconds = 180
	}
	if c.Align.MaxPartDeltaSeconds < 1 {
		c.Align.MaxPartDeltaSeconds = 180
	}
	return nil
}
