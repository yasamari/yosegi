package merger

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yasamari/yosegi/internal/config"
	"github.com/yasamari/yosegi/internal/jikkyo"
	"github.com/yasamari/yosegi/internal/syobocal"
)

func TestMergerIncludesFirstRunAndExcludesPaidChannels(t *testing.T) {
	// Target: BS11 (ChID=128) rerun on 2026-04-05 23:00-23:30
	// Same-cour MX (ChID=19): 2026-04-05 21:30-22:00
	// First-run MX (ChID=19): 2018-10-06 23:30-00:00
	// Paid AT-X (ChID=20, jk333): 2018-10-08 21:00-21:30 -> must be excluded by default!
	scSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("TID") == "5053" {
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><ProgLookupResponse><Result><Code>200</Code></Result><ProgItems>
				<ProgItem><PID>1</PID><TID>5053</TID><ChID>19</ChID><StTime>2018-10-06 23:30:00</StTime><EdTime>2018-10-07 00:00:00</EdTime><Count>1</Count><Flag>2</Flag><Deleted>0</Deleted></ProgItem>
				<ProgItem><PID>2</PID><TID>5053</TID><ChID>20</ChID><StTime>2018-10-08 21:00:00</StTime><EdTime>2018-10-08 21:30:00</EdTime><Count>1</Count><Flag>2</Flag><Deleted>0</Deleted></ProgItem>
				<ProgItem><PID>3</PID><TID>5053</TID><ChID>19</ChID><StTime>2026-04-05 21:30:00</StTime><EdTime>2026-04-05 22:00:00</EdTime><Count>1</Count><Flag>10</Flag><Deleted>0</Deleted></ProgItem>
				<ProgItem><PID>4</PID><TID>5053</TID><ChID>128</ChID><StTime>2026-04-05 23:00:00</StTime><EdTime>2026-04-05 23:30:00</EdTime><Count>1</Count><Flag>10</Flag><Deleted>0</Deleted></ProgItem>
			</ProgItems></ProgLookupResponse>`))
			return
		}
		// Range lookup for BS11
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><ProgLookupResponse><Result><Code>200</Code></Result><ProgItems>
			<ProgItem><PID>4</PID><TID>5053</TID><ChID>128</ChID><StTime>2026-04-05 23:00:00</StTime><EdTime>2026-04-05 23:30:00</EdTime><Count>1</Count><Flag>10</Flag><Deleted>0</Deleted></ProgItem>
		</ProgItems></ProgLookupResponse>`))
	}))
	defer scSrv.Close()

	var atxRequested bool
	jkSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/kakolog/jk333" {
			atxRequested = true
		}
		st := r.URL.Query().Get("starttime")
		var startUnix int64
		_, _ = fmt.Sscan(st, &startUnix)
		// Emit a couple of chats including "B" anchor at +900s
		chats := []jikkyo.PacketItem{
			{Chat: jikkyo.Chat{Thread: r.URL.Path + "_" + st, No: "1", Date: fmt.Sprintf("%d", startUnix+100), Content: "hello from " + r.URL.Path}},
			{Chat: jikkyo.Chat{Thread: r.URL.Path + "_" + st, No: "2", Date: fmt.Sprintf("%d", startUnix+900), Content: "B"}},
			{Chat: jikkyo.Chat{Thread: r.URL.Path + "_" + st, No: "3", Date: fmt.Sprintf("%d", startUnix+901), Content: "B"}},
		}
		_ = json.NewEncoder(w).Encode(jikkyo.Packet{Packet: chats})
	}))
	defer jkSrv.Close()

	cfg := config.Default()
	cfg.Upstream.BaseURL = jkSrv.URL
	cfg.Syobocal.BaseURL = scSrv.URL
	cfg.Cache.Path = ""

	jkClient := jikkyo.NewClient(cfg.Upstream, cfg.Cache, nil)
	scClient := syobocal.NewClient(cfg.Syobocal, cfg.Cache, nil)
	mapper := syobocal.NewChannelMapper(nil)
	m := New(cfg, jkClient, scClient, mapper, nil)
	m.nowFunc = func() time.Time { return time.Date(2026, 4, 10, 0, 0, 0, 0, syobocal.JST) }

	// Request with +-10s recording margins
	reqStart := time.Date(2026, 4, 5, 22, 59, 50, 0, syobocal.JST).Unix()
	reqEnd := time.Date(2026, 4, 5, 23, 30, 10, 0, syobocal.JST).Unix()

	res, err := m.Merge(context.Background(), "jk211", reqStart, reqEnd)
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if atxRequested {
		t.Fatalf("paid channel jk333 (AT-X) should have been excluded")
	}
	if res.Report.Passthrough {
		t.Fatalf("expected merge, got passthrough: %s", res.Report.PassthroughWhy)
	}
	if len(res.Report.Programs) != 1 || len(res.Report.Programs[0].Sources) != 2 {
		t.Fatalf("expected 1 program with 2 sources (2018 MX first-run + 2026 MX same-cour), got %+v", res.Report.Programs)
	}
	if res.Report.FinalComments != 9 {
		t.Fatalf("expected 3 base + 6 source = 9 comments, got %d", res.Report.FinalComments)
	}
}

func TestMergerPassthroughWhenNonAnime(t *testing.T) {
	scSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><ProgLookupResponse><Result><Code>200</Code></Result><ProgItems></ProgItems></ProgLookupResponse>`))
	}))
	defer scSrv.Close()

	jkSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jikkyo.Packet{
			Packet: []jikkyo.PacketItem{
				{Chat: jikkyo.Chat{Thread: "lv1", No: "1", Date: "1700000100", Content: "news"}},
			},
		})
	}))
	defer jkSrv.Close()

	cfg := config.Default()
	cfg.Upstream.BaseURL = jkSrv.URL
	cfg.Syobocal.BaseURL = scSrv.URL

	m := New(cfg, jikkyo.NewClient(cfg.Upstream, cfg.Cache, nil), syobocal.NewClient(cfg.Syobocal, cfg.Cache, nil), syobocal.NewChannelMapper(nil), nil)
	res, err := m.Merge(context.Background(), "jk1", 1700000000, 1700001800)
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if !res.Report.Passthrough {
		t.Fatalf("expected passthrough for non-anime")
	}
	if len(res.Chats) != 1 || res.Chats[0].Content != "news" {
		t.Fatalf("unexpected chats: %+v", res.Chats)
	}
}
