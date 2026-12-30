package cache

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sync/singleflight"
)

const (
	headerSize       = 17 // 8B expiresAt + 8B createdAt + 1B flags
	flagGzip         = 1 << 0
	gzipThreshold    = 512
	pruneEveryWrites = 64
)

var entriesBucket = []byte("entries")

// Store provides a persistent TTL key-value cache backed by bbolt (or in-memory if path is empty),
// with singleflight deduplication and gzip compression.
type Store struct {
	db        *bolt.DB
	maxBytes  int64
	sf        singleflight.Group
	writes    atomic.Int64
	nowFunc   func() time.Time
	memMu     sync.RWMutex
	mem       map[string]memEntry
}

type memEntry struct {
	data      []byte
	expiresAt time.Time
}

func Open(path string, maxSizeMB int) (*Store, error) {
	s := &Store{
		maxBytes: int64(maxSizeMB) * 1024 * 1024,
		nowFunc:  time.Now,
	}
	if path == "" {
		s.mem = make(map[string]memEntry)
		return s, nil
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create cache dir %q: %w", dir, err)
	}

	db, err := bolt.Open(path, 0o640, &bolt.Options{Timeout: 3 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open bbolt cache %q: %w", path, err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(entriesBucket)
		return err
	}); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init cache bucket: %w", err)
	}
	s.db = db
	return s, nil
}

func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func makeKey(namespace, key string) string {
	return namespace + "\x00" + key
}

func (s *Store) Get(namespace, key string) ([]byte, bool) {
	now := s.nowFunc()
	fullKey := makeKey(namespace, key)

	if s.db == nil {
		s.memMu.RLock()
		e, ok := s.mem[fullKey]
		s.memMu.RUnlock()
		if !ok || now.After(e.expiresAt) {
			return nil, false
		}
		out := make([]byte, len(e.data))
		copy(out, e.data)
		return out, true
	}

	var raw []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(entriesBucket)
		if b == nil {
			return nil
		}
		v := b.Get([]byte(fullKey))
		if len(v) < headerSize {
			return nil
		}
		raw = append([]byte(nil), v...)
		return nil
	})
	if err != nil || len(raw) < headerSize {
		return nil, false
	}

	expiresUnix := int64(binary.BigEndian.Uint64(raw[0:8]))
	if now.Unix() > expiresUnix {
		return nil, false
	}
	flags := raw[16]
	payload := raw[headerSize:]
	if flags&flagGzip != 0 {
		zr, err := gzip.NewReader(bytes.NewReader(payload))
		if err != nil {
			return nil, false
		}
		defer zr.Close()
		decoded, err := io.ReadAll(zr)
		if err != nil {
			return nil, false
		}
		return decoded, true
	}
	return payload, true
}

func (s *Store) Set(namespace, key string, data []byte, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	now := s.nowFunc()
	expiresAt := now.Add(ttl)
	fullKey := makeKey(namespace, key)

	if s.db == nil {
		cp := make([]byte, len(data))
		copy(cp, data)
		s.memMu.Lock()
		s.mem[fullKey] = memEntry{data: cp, expiresAt: expiresAt}
		s.memMu.Unlock()
		return nil
	}

	var flags byte
	payload := data
	if len(data) >= gzipThreshold {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(data); err == nil && zw.Close() == nil && buf.Len() < len(data) {
			payload = buf.Bytes()
			flags |= flagGzip
		}
	}

	val := make([]byte, headerSize+len(payload))
	binary.BigEndian.PutUint64(val[0:8], uint64(expiresAt.Unix()))
	binary.BigEndian.PutUint64(val[8:16], uint64(now.Unix()))
	val[16] = flags
	copy(val[headerSize:], payload)

	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(entriesBucket)
		return b.Put([]byte(fullKey), val)
	})
	if err != nil {
		return err
	}

	if s.writes.Add(1)%pruneEveryWrites == 0 {
		_ = s.Prune()
	}
	return nil
}

// GetOrFetch returns cached bytes or invokes fetch (deduplicated with singleflight).
// If fetch returns ttl <= 0, the result is not cached.
func (s *Store) GetOrFetch(ctx context.Context, namespace, key string, fetch func(context.Context) ([]byte, time.Duration, error)) ([]byte, bool, error) {
	if data, ok := s.Get(namespace, key); ok {
		return data, true, nil
	}

	sfKey := makeKey(namespace, key)
	ch := s.sf.DoChan(sfKey, func() (any, error) {
		if data, ok := s.Get(namespace, key); ok {
			return fetchResult{data: data, hit: true}, nil
		}
		// Use a background-derived context with timeout so one cancelled caller doesn't abort peers,
		// while still honoring a reasonable deadline from the initiating context.
		fetchCtx := context.WithoutCancel(ctx)
		if dl, ok := ctx.Deadline(); ok {
			var cancel context.CancelFunc
			fetchCtx, cancel = context.WithDeadline(fetchCtx, dl)
			defer cancel()
		}
		data, ttl, err := fetch(fetchCtx)
		if err != nil {
			return nil, err
		}
		if ttl > 0 {
			_ = s.Set(namespace, key, data, ttl)
		}
		return fetchResult{data: data, hit: false}, nil
	})

	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, false, res.Err
		}
		fr := res.Val.(fetchResult)
		return fr.data, fr.hit, nil
	}
}

type fetchResult struct {
	data []byte
	hit  bool
}

// Prune removes expired entries and, if total stored payload exceeds maxBytes, evicts oldest entries.
func (s *Store) Prune() error {
	if s.db == nil {
		now := s.nowFunc()
		s.memMu.Lock()
		for k, v := range s.mem {
			if now.After(v.expiresAt) {
				delete(s.mem, k)
			}
		}
		s.memMu.Unlock()
		return nil
	}

	nowUnix := s.nowFunc().Unix()
	type meta struct {
		key       []byte
		createdAt int64
		size      int64
	}

	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(entriesBucket)
		if b == nil {
			return nil
		}
		var expired [][]byte
		var live []meta
		var totalSize int64

		_ = b.ForEach(func(k, v []byte) error {
			if len(v) < headerSize {
				expired = append(expired, append([]byte(nil), k...))
				return nil
			}
			exp := int64(binary.BigEndian.Uint64(v[0:8]))
			created := int64(binary.BigEndian.Uint64(v[8:16]))
			if nowUnix > exp {
				expired = append(expired, append([]byte(nil), k...))
				return nil
			}
			sz := int64(len(k) + len(v))
			totalSize += sz
			live = append(live, meta{
				key:       append([]byte(nil), k...),
				createdAt: created,
				size:      sz,
			})
			return nil
		})

		for _, k := range expired {
			_ = b.Delete(k)
		}

		if s.maxBytes > 0 && totalSize > s.maxBytes {
			sort.Slice(live, func(i, j int) bool {
				return live[i].createdAt < live[j].createdAt
			})
			target := (s.maxBytes * 8) / 10
			for _, m := range live {
				if totalSize <= target {
					break
				}
				_ = b.Delete(m.key)
				totalSize -= m.size
			}
		}
		return nil
	})
}
