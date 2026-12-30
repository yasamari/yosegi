package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yasamari/yosegi/internal/config"
	"github.com/yasamari/yosegi/internal/jikkyo"
	"github.com/yasamari/yosegi/internal/merger"
)

type Server struct {
	cfg     config.Config
	merger  *merger.Merger
	logger  *slog.Logger
	mux     *http.ServeMux
	nowFunc func() time.Time
}

func New(cfg config.Config, m *merger.Merger, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		cfg:     cfg,
		merger:  m,
		logger:  logger,
		mux:     http.NewServeMux(),
		nowFunc: time.Now,
	}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /api/kakolog/{jk_id}", s.handleKakolog)
	if s.cfg.Server.EnableDebugEndpoint {
		s.mux.HandleFunc("GET /api/debug/merge/{jk_id}", s.handleDebugMerge)
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

func (s *Server) handleKakolog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	jkID := r.PathValue("jk_id")
	q := r.URL.Query()
	startRaw := q.Get("starttime")
	endRaw := q.Get("endtime")
	format := strings.ToLower(q.Get("format"))

	// Validate required parameters (always JSON error on missing params or invalid format, matching upstream)
	if jkID == "" || startRaw == "" || endRaw == "" || format == "" {
		writeError(w, "json", "必要なパラメータが存在しません。")
		return
	}
	if format != "xml" && format != "json" {
		writeError(w, "json", "フォーマットは XML または JSON 形式である必要があります。")
		return
	}
	if !jikkyo.IsValidJikkyoIDFormat(jkID) {
		writeError(w, format, "指定された実況 ID は存在しません。")
		return
	}

	startUnix, errStart := strconv.ParseInt(startRaw, 10, 64)
	endUnix, errEnd := strconv.ParseInt(endRaw, 10, 64)
	nowUnix := s.nowFunc().Unix()
	if errStart != nil || errEnd != nil || startUnix < 0 || endUnix < 0 || startUnix > nowUnix+60 || endUnix > nowUnix+60 {
		writeError(w, format, "取得開始時刻または取得終了時刻が不正です。")
		return
	}
	if startUnix == endUnix {
		writeError(w, format, "取得開始時刻と取得終了時刻が同じ時刻です。")
		return
	}
	if startUnix > endUnix {
		writeError(w, format, "指定された取得開始時刻は取得終了時刻よりも後です。")
		return
	}
	if endUnix-startUnix > jikkyo.MaxQueryRangeSeconds {
		writeError(w, format, "3日分を超えるコメントを一度に取得することはできません。数日分かに分けて取得するようにしてください。")
		return
	}

	res, err := s.merger.Merge(r.Context(), jkID, startUnix, endUnix)
	if err != nil {
		var apiErr *jikkyo.UpstreamAPIError
		if errors.As(err, &apiErr) {
			writeError(w, format, apiErr.Message)
			return
		}
		s.logger.Error("merge failed", "jk_id", jkID, "start", startUnix, "end", endUnix, "error", err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(jikkyo.EncodeErrorJSON("上流の過去ログ API からの取得に失敗しました。"))
		return
	}

	s.logger.Info("served kakolog",
		"jk_id", jkID,
		"format", format,
		"base_comments", res.Report.BaseComments,
		"final_comments", res.Report.FinalComments,
		"passthrough", res.Report.Passthrough,
		"programs", len(res.Report.Programs),
		"elapsed", res.Report.Elapsed,
	)

	var (
		body        []byte
		contentType string
	)
	if format == "xml" {
		body, err = jikkyo.EncodeXML(res.Chats)
		contentType = "application/xml; charset=utf-8"
	} else {
		body, err = jikkyo.EncodeJSON(res.Chats)
		contentType = "application/json; charset=utf-8"
	}
	if err != nil {
		s.logger.Error("encode response failed", "format", format, "error", err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write(jikkyo.EncodeErrorJSON("レスポンスの生成に失敗しました。"))
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Yosegi-Base-Comments", strconv.Itoa(res.Report.BaseComments))
	w.Header().Set("X-Yosegi-Final-Comments", strconv.Itoa(res.Report.FinalComments))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (s *Server) handleDebugMerge(w http.ResponseWriter, r *http.Request) {
	jkID := r.PathValue("jk_id")
	q := r.URL.Query()
	startUnix, errStart := strconv.ParseInt(q.Get("starttime"), 10, 64)
	endUnix, errEnd := strconv.ParseInt(q.Get("endtime"), 10, 64)
	if jkID == "" || errStart != nil || errEnd != nil || startUnix >= endUnix {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid parameters"}` + "\n"))
		return
	}

	res, err := s.merger.Merge(r.Context(), jkID, startUnix, endUnix)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(jikkyo.EncodeErrorJSON(fmt.Sprintf("merge error: %v", err)))
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res.Report)
}

func writeError(w http.ResponseWriter, format, msg string) {
	if format == "xml" {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jikkyo.EncodeErrorXML(msg))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(jikkyo.EncodeErrorJSON(msg))
}
