package syobocal

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yasamari/yosegi/internal/cache"
	"github.com/yasamari/yosegi/internal/config"
)

// JST is fixed UTC+9 so timestamp parsing works even in minimal containers without tzdata.
var JST = time.FixedZone("JST", 9*3600)

const (
	FlagAttention = 1 << 0 // 注
	FlagNew       = 1 << 1 // 新
	FlagFinal     = 1 << 2 // 終
	FlagRerun     = 1 << 3 // 再
)

// Program represents a single broadcast entry from Syobocal ProgLookup.
type Program struct {
	PID       int
	TID       int
	ChID      int
	StartTime time.Time
	EndTime   time.Time
	StOffset  int
	Count     string
	SubTitle  string
	Flag      int
	Deleted   bool
	Warn      int
}

func (p Program) IsRerun() bool {
	return p.Flag&FlagRerun != 0
}

func (p Program) Duration() time.Duration {
	return p.EndTime.Sub(p.StartTime)
}

// OverlapSeconds returns the overlap duration in seconds between the program and [startUnix, endUnix].
func (p Program) OverlapSeconds(startUnix, endUnix int64) int64 {
	s := max(p.StartTime.Unix(), startUnix)
	e := min(p.EndTime.Unix(), endUnix)
	if e <= s {
		return 0
	}
	return e - s
}

type Client struct {
	baseURL             string
	userAgent           string
	httpClient          *http.Client
	cache               *cache.Store
	recentTTL           time.Duration
	archiveTTL          time.Duration
	archiveAgeThreshold time.Duration
	nowFunc             func() time.Time
}

func NewClient(cfg config.SyobocalConfig, cacheCfg config.CacheConfig, store *cache.Store) *Client {
	return &Client{
		baseURL:             strings.TrimRight(cfg.BaseURL, "/"),
		userAgent:           cfg.UserAgent,
		httpClient:          &http.Client{Timeout: cfg.RequestTimeout.Duration},
		cache:               store,
		recentTTL:           cacheCfg.ProgLookupRecentTTL.Duration,
		archiveTTL:          cacheCfg.ProgLookupArchiveTTL.Duration,
		archiveAgeThreshold: cacheCfg.ArchiveAgeThreshold.Duration,
		nowFunc:             time.Now,
	}
}

// LookupByChannelAndRange fetches programs on chIDs overlapping [startUnix, endUnix].
// To maximize cache hit rates across slight recording margins, queries are snapped to JST day boundaries.
func (c *Client) LookupByChannelAndRange(ctx context.Context, chIDs []int, startUnix, endUnix int64) ([]Program, error) {
	if len(chIDs) == 0 {
		return nil, nil
	}

	// Snap to JST day boundaries (with 1-hour padding before/after to handle midnight-spanning shows)
	startJST := time.Unix(startUnix, 0).In(JST).Add(-time.Hour)
	endJST := time.Unix(endUnix, 0).In(JST).Add(time.Hour)
	dayStart := time.Date(startJST.Year(), startJST.Month(), startJST.Day(), 0, 0, 0, 0, JST)
	dayEnd := time.Date(endJST.Year(), endJST.Month(), endJST.Day(), 23, 59, 59, 0, JST)

	chParts := make([]string, len(chIDs))
	for i, id := range chIDs {
		chParts[i] = strconv.Itoa(id)
	}
	chParam := strings.Join(chParts, ",")
	rangeParam := fmt.Sprintf("%s-%s", dayStart.Format("20060102_150405"), dayEnd.Format("20060102_150405"))
	cacheKey := fmt.Sprintf("range:%s:%s", chParam, rangeParam)

	params := url.Values{
		"Command": {"ProgLookup"},
		"ChID":    {chParam},
		"Range":   {rangeParam},
	}

	raw, err := c.fetchCachedXML(ctx, cacheKey, params, dayEnd.Unix())
	if err != nil {
		return nil, err
	}
	all, err := parseProgLookupXML(raw)
	if err != nil {
		return nil, err
	}

	// Filter down to programs that actually overlap [startUnix, endUnix] and are not deleted
	var out []Program
	for _, p := range all {
		if p.Deleted {
			continue
		}
		if p.OverlapSeconds(startUnix, endUnix) > 0 {
			out = append(out, p)
		}
	}
	return out, nil
}

// LookupByTitleAndCount fetches all broadcasts of a specific episode (TID + Count).
func (c *Client) LookupByTitleAndCount(ctx context.Context, tid int, count string) ([]Program, error) {
	if tid <= 0 || strings.TrimSpace(count) == "" {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("ep:%d:%s", tid, count)
	params := url.Values{
		"Command": {"ProgLookup"},
		"TID":     {strconv.Itoa(tid)},
		"Count":   {count},
	}

	// Episode broadcast list may get new rebroadcasts added over time, so use recentTTL (30m)
	raw, err := c.fetchCachedXMLWithTTL(ctx, cacheKey, params, c.recentTTL)
	if err != nil {
		return nil, err
	}
	all, err := parseProgLookupXML(raw)
	if err != nil {
		return nil, err
	}

	var out []Program
	for _, p := range all {
		if p.Deleted {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (c *Client) fetchCachedXML(ctx context.Context, cacheKey string, params url.Values, rangeEndUnix int64) ([]byte, error) {
	ttl := c.recentTTL
	if c.nowFunc().Sub(time.Unix(rangeEndUnix, 0)) >= c.archiveAgeThreshold {
		ttl = c.archiveTTL
	}
	return c.fetchCachedXMLWithTTL(ctx, cacheKey, params, ttl)
}

func (c *Client) fetchCachedXMLWithTTL(ctx context.Context, cacheKey string, params url.Values, ttl time.Duration) ([]byte, error) {
	fetchFn := func(fctx context.Context) ([]byte, time.Duration, error) {
		endpoint := fmt.Sprintf("%s/db.php?%s", c.baseURL, params.Encode())
		req, err := http.NewRequestWithContext(fctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, 0, err
		}
		if c.userAgent != "" {
			req.Header.Set("User-Agent", c.userAgent)
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, 0, fmt.Errorf("syobocal request: %w", err)
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, 0, fmt.Errorf("read syobocal response: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("syobocal returned HTTP %d", resp.StatusCode)
		}
		if _, err := parseProgLookupXML(body); err != nil {
			return nil, 0, err
		}
		return body, ttl, nil
	}

	if c.cache != nil {
		raw, _, err := c.cache.GetOrFetch(ctx, "syobocal", cacheKey, fetchFn)
		return raw, err
	}
	raw, _, err := fetchFn(ctx)
	return raw, err
}

type progLookupResponse struct {
	Result struct {
		Code    int    `xml:"Code"`
		Message string `xml:"Message"`
	} `xml:"Result"`
	ProgItems struct {
		Items []progLookupItem `xml:"ProgItem"`
	} `xml:"ProgItems"`
}

type progLookupItem struct {
	PID      int    `xml:"PID"`
	TID      int    `xml:"TID"`
	ChID     int    `xml:"ChID"`
	StTime   string `xml:"StTime"`
	EdTime   string `xml:"EdTime"`
	StOffset int    `xml:"StOffset"`
	Count    string `xml:"Count"`
	SubTitle string `xml:"SubTitle"`
	Flag     int    `xml:"Flag"`
	Deleted  int    `xml:"Deleted"`
	Warn     int    `xml:"Warn"`
}

func parseProgLookupXML(raw []byte) ([]Program, error) {
	var resp progLookupResponse
	if err := xml.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse syobocal ProgLookup XML: %w", err)
	}
	if resp.Result.Code != 0 && resp.Result.Code != 200 {
		return nil, fmt.Errorf("syobocal API error %d: %s", resp.Result.Code, resp.Result.Message)
	}

	programs := make([]Program, 0, len(resp.ProgItems.Items))
	for _, item := range resp.ProgItems.Items {
		st, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(item.StTime), JST)
		if err != nil {
			continue
		}
		ed, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(item.EdTime), JST)
		if err != nil {
			continue
		}
		programs = append(programs, Program{
			PID:       item.PID,
			TID:       item.TID,
			ChID:      item.ChID,
			StartTime: st,
			EndTime:   ed,
			StOffset:  item.StOffset,
			Count:     strings.TrimSpace(item.Count),
			SubTitle:  strings.TrimSpace(item.SubTitle),
			Flag:      item.Flag,
			Deleted:   item.Deleted != 0,
			Warn:      item.Warn,
		})
	}
	return programs, nil
}
