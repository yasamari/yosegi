package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadTOML(t *testing.T) {
	p := filepath.Join(t.TempDir(), "yosegi.toml")
	content := `
[server]
listen_address = "127.0.0.1:9999"
read_timeout = "20s"
enable_debug_endpoint = true

[syobocal.channel_map_overrides]
jk9 = [19, 187]

[merge]
broadcast_scope = "same_cour"
max_source_broadcasts = 2
exclude_channels = ["jk333"]

[align]
max_shift_seconds = 120
`
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp toml: %v", err)
	}

	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.ListenAddress != "127.0.0.1:9999" {
		t.Fatalf("unexpected listen_address: %q", cfg.Server.ListenAddress)
	}
	if cfg.Server.ReadTimeout.Duration != 20*time.Second {
		t.Fatalf("unexpected read_timeout: %v", cfg.Server.ReadTimeout.Duration)
	}
	if !cfg.Server.EnableDebugEndpoint {
		t.Fatalf("expected enable_debug_endpoint=true")
	}
	if cfg.Merge.BroadcastScope != "same_cour" || cfg.Merge.MaxSourceBroadcasts != 2 {
		t.Fatalf("unexpected merge config: %+v", cfg.Merge)
	}
	if len(cfg.Syobocal.ChannelMapOverrides["jk9"]) != 2 {
		t.Fatalf("unexpected channel_map_overrides: %+v", cfg.Syobocal.ChannelMapOverrides)
	}
	if cfg.Align.MaxShiftSeconds != 120 {
		t.Fatalf("unexpected max_shift_seconds: %d", cfg.Align.MaxShiftSeconds)
	}
	// Unspecified fields retain defaults
	if cfg.Upstream.BaseURL != "https://jikkyo.tsukumijima.net" {
		t.Fatalf("expected default upstream.base_url, got %q", cfg.Upstream.BaseURL)
	}
}
