package jikkyo

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yasamari/yosegi/internal/cache"
	"github.com/yasamari/yosegi/internal/config"
)

// Client fetches past comments from an upstream kakolog API with concurrency limiting and caching.
type Client struct {
	baseURL             string
	userAgent           string
	httpClient          *http.Client
	cache               *cache.Store
	sem                 chan struct{}
	recentTTL           time.Duration
	archiveTTL          time.Duration
	archiveAgeThreshold time.Duration
	nowFunc             func() time.Time
}

func NewClient(upCfg config.UpstreamConfig, cacheCfg config.CacheConfig, store *cache.Store) *Client {
	conc := upCfg.MaxConcurrency
	if conc < 1 {
		conc = 1
	}
	return &Client{
		baseURL:             strings.TrimRight(upCfg.BaseURL, "/"),
		userAgent:           upCfg.UserAgent,
		httpClient:          &http.Client{Timeout: upCfg.RequestTimeout.Duration},
		cache:               store,
		sem:                 make(chan struct{}, conc),
		recentTTL:           cacheCfg.KakologRecentTTL.Duration,
		archiveTTL:          cacheCfg.KakologArchiveTTL.Duration,
		archiveAgeThreshold: cacheCfg.ArchiveAgeThreshold.Duration,
		nowFunc:             time.Now,
	}
}

// Fetch retrieves comments for jkID in [startTime, endTime] (Unix seconds).
func (c *Client) Fetch(ctx context.Context, jkID string, startTime, endTime int64) ([]Chat, bool, error) {
	cacheKey := fmt.Sprintf("%s:%d:%d", jkID, startTime, endTime)

	fetchFn := func(fctx context.Context) ([]byte, time.Duration, error) {
		select {
		case c.sem <- struct{}{}:
			defer func() { <-c.sem }()
		case <-fctx.Done():
			return nil, 0, fctx.Err()
		}

		url := fmt.Sprintf("%s/api/kakolog/%s?starttime=%d&endtime=%d&format=json", c.baseURL, jkID, startTime, endTime)
		req, err := http.NewRequestWithContext(fctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, 0, err
		}
		if c.userAgent != "" {
			req.Header.Set("User-Agent", c.userAgent)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, 0, fmt.Errorf("fetch upstream kakolog %s: %w", jkID, err)
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, 0, fmt.Errorf("read upstream kakolog %s: %w", jkID, err)
		}
		if resp.StatusCode != http.StatusOK {
			// Still try to parse upstream JSON error message if present
			if _, decodeErr := DecodeJSON(body); decodeErr != nil {
				if apiErr, ok := decodeErr.(*UpstreamAPIError); ok {
					return nil, 0, apiErr
				}
			}
			return nil, 0, fmt.Errorf("upstream kakolog %s returned HTTP %d", jkID, resp.StatusCode)
		}

		// Validate JSON & detect application-level errors before caching
		chats, err := DecodeJSON(body)
		if err != nil {
			return nil, 0, err
		}

		ttl := c.ttlForRange(endTime, len(chats) == 0)
		return body, ttl, nil
	}

	var (
		raw []byte
		hit bool
		err error
	)
	if c.cache != nil {
		raw, hit, err = c.cache.GetOrFetch(ctx, "kakolog", cacheKey, fetchFn)
	} else {
		raw, _, err = fetchFn(ctx)
	}
	if err != nil {
		return nil, false, err
	}

	chats, err := DecodeJSON(raw)
	if err != nil {
		return nil, hit, err
	}
	return chats, hit, nil
}

func (c *Client) ttlForRange(endTime int64, isEmpty bool) time.Duration {
	age := c.nowFunc().Sub(time.Unix(endTime, 0))
	if age < c.archiveAgeThreshold {
		return c.recentTTL
	}
	if isEmpty {
		// Cache empty historical ranges for a shorter duration just in case archives are backfilled
		if c.recentTTL*6 < c.archiveTTL {
			return c.recentTTL * 6
		}
	}
	return c.archiveTTL
}
