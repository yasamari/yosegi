package cache

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStoreBoltPersistenceAndTTL(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.bolt")
	s, err := Open(dbPath, 16)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	now := time.Date(2026, 4, 5, 12, 0, 0, 0, time.UTC)
	s.nowFunc = func() time.Time { return now }

	// Payload > 512 bytes exercises gzip compression
	large := make([]byte, 2048)
	for i := range large {
		large[i] = byte('a' + (i % 26))
	}

	if err := s.Set("ns", "k1", large, 10*time.Second); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, ok := s.Get("ns", "k1")
	if !ok || string(got) != string(large) {
		t.Fatalf("Get mismatch: ok=%v len=%d", ok, len(got))
	}

	// Advance clock past TTL
	now = now.Add(15 * time.Second)
	if _, ok := s.Get("ns", "k1"); ok {
		t.Fatalf("expected cache miss after TTL expiry")
	}
	if err := s.Prune(); err != nil {
		t.Fatalf("Prune: %v", err)
	}
}

func TestStoreSingleflight(t *testing.T) {
	s, err := Open("", 1)
	if err != nil {
		t.Fatalf("Open mem: %v", err)
	}
	defer s.Close()

	var calls atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			val, _, err := s.GetOrFetch(context.Background(), "ns", "shared", func(ctx context.Context) ([]byte, time.Duration, error) {
				calls.Add(1)
				time.Sleep(30 * time.Millisecond)
				return []byte("ok"), time.Minute, nil
			})
			if err != nil || string(val) != "ok" {
				t.Errorf("unexpected GetOrFetch result: %q %v", val, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("expected singleflight to deduplicate to 1 call, got %d", calls.Load())
	}
}
