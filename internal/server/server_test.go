package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yasamari/yosegi/internal/config"
	"github.com/yasamari/yosegi/internal/jikkyo"
	"github.com/yasamari/yosegi/internal/merger"
	"github.com/yasamari/yosegi/internal/syobocal"
)

func TestServerValidationAndFormats(t *testing.T) {
	jkSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jikkyo.Packet{
			Packet: []jikkyo.PacketItem{
				{Chat: jikkyo.Chat{Thread: "lv1", No: "1", Date: "1700000100", Content: "test"}},
			},
		})
	}))
	defer jkSrv.Close()

	cfg := config.Default()
	cfg.Upstream.BaseURL = jkSrv.URL
	cfg.Merge.Enabled = false
	cfg.Server.EnableDebugEndpoint = true

	m := merger.New(cfg, jikkyo.NewClient(cfg.Upstream, cfg.Cache, nil), nil, syobocal.NewChannelMapper(nil), nil)
	s := New(cfg, m, nil)
	s.nowFunc = func() time.Time { return time.Unix(1800000000, 0) }

	// Missing parameter -> HTTP 200 JSON error
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/kakolog/jk1?starttime=1700000000&format=xml", nil)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "必要なパラメータが存在しません。") {
		t.Fatalf("unexpected missing param response: %d %s", rec.Code, rec.Body.String())
	}

	// Same start and end time -> XML error when format=xml
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/kakolog/jk1?starttime=1700000000&endtime=1700000000&format=xml", nil)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<error>取得開始時刻と取得終了時刻が同じ時刻です。</error>") {
		t.Fatalf("unexpected same time xml response: %d %s", rec.Code, rec.Body.String())
	}

	// >3 days range
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/kakolog/jk1?starttime=1700000000&endtime=1700400000&format=json", nil)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "3日分を超える") {
		t.Fatalf("unexpected range limit response: %d %s", rec.Code, rec.Body.String())
	}

	// Valid JSON response
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/kakolog/jk1?starttime=1700000000&endtime=1700001800&format=json", nil)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("unexpected valid json response: %d headers=%v", rec.Code, rec.Header())
	}
	if !strings.Contains(rec.Body.String(), `"content":"test"`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}

	// Valid XML response
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/kakolog/jk1?starttime=1700000000&endtime=1700001800&format=xml", nil)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ">test</chat>") {
		t.Fatalf("unexpected valid xml response: %d %s", rec.Code, rec.Body.String())
	}
}
