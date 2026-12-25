package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestToFixed1(t *testing.T) {
	for in, want := range map[float64]float64{4.25: 4.3, 4.35: 4.3, 1.45: 1.4, 0.05: 0.1, 2.75: 2.8, 5: 5, 0: 0, 9.96: 10} {
		if got := toFixed1(in); got != want {
			t.Errorf("toFixed1(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestParseJSDate(t *testing.T) {
	for in, want := range map[string]string{
		"2026-01-04":                "2026-01-04T00:00:00.000Z",
		"2026":                      "2026-01-01T00:00:00.000Z",
		"2026-1-4":                  "2026-01-04T00:00:00.000Z",
		"2026-01-04T10:00:00+04:00": "2026-01-04T06:00:00.000Z",
		"2026-01-04T10:00:00.123Z":  "2026-01-04T10:00:00.123Z",
	} {
		got, err := parseJSDate(in)
		if err != nil || got.Format(jsTimeLayout) != want {
			t.Errorf("parseJSDate(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := parseJSDate("garbage"); err == nil {
		t.Error("garbage was accepted")
	}
}

func TestParseAnalysis(t *testing.T) {
	for in, want := range map[string]Analysis{
		"```json\n{\"status\":\"Bad\",\"score\":2.5,\"rationale\":\"a {b}\"}\n```": {"Bad", 2.5, "a {b}"},
		`{"status":"Good","rationale":"x"}`:                                        {"Good", 5, "x"},
		"A GOOD day":                                                               {"Good", 7, "A GOOD day"},
		"awful":                                                                    {"Bad", 3, "awful"},
	} {
		if got, err := parseAnalysis(in); err != nil || got != want {
			t.Errorf("parseAnalysis(%q) = %+v, %v", in, got, err)
		}
	}
	for _, in := range []string{`{bad}`, `{"score":1}`, `{"status":"Bad","score":"2","rationale":"x"}`} {
		if _, err := parseAnalysis(in); err == nil {
			t.Errorf("parseAnalysis(%q) was accepted", in)
		}
	}
}

func TestPoolConfigAcceptsPrismaURL(t *testing.T) {
	cfg, err := poolConfig("postgresql://u:p%40w@db:5432/x?schema=public&connection_limit=3&pool_timeout=5&sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConns != 3 || cfg.ConnConfig.Password != "p@w" || len(cfg.ConnConfig.RuntimeParams) != 0 {
		t.Errorf("MaxConns=%d params=%v", cfg.MaxConns, cfg.ConnConfig.RuntimeParams)
	}
	cfg, err = poolConfig("postgresql://u:p@db/x?schema=other")
	if err != nil || cfg.ConnConfig.RuntimeParams["search_path"] != `"other"` {
		t.Errorf("params=%v err=%v", cfg.ConnConfig.RuntimeParams, err)
	}
}

func TestBuildPrompt(t *testing.T) {
	got := buildPrompt([]json.RawMessage{[]byte(`{"title":"A & B <x>","description":null}`), []byte(`{"title":"C"}`)})
	if want := "Analyze these 20 headlines from today:\n1. A & B <x>: null\n2. C: undefined"; got != want {
		t.Errorf("got %q", got)
	}
}

func TestPickClose(t *testing.T) {
	s := series{"2026-01-02": 100.5, "2026-01-05": 200.4}
	day := func(d string) time.Time { v, _ := parseJSDate(d); return v }
	if v := s.pickClose(day("2026-01-04")); v == nil || *v != 101 {
		t.Errorf("weekend should use the previous close, got %v", v)
	}
	if v := s.pickClose(day("2026-01-01")); v != nil {
		t.Errorf("no earlier close should be nil, got %v", *v)
	}
	if v := series(nil).pickClose(day("2026-01-01")); v != nil {
		t.Error("nil series should be nil")
	}
}

func testMarket(url string) *marketClient {
	return &marketClient{apiKey: "SECRET", baseURL: url, spacing: time.Millisecond, retryDelay: time.Millisecond}
}

func captureLog(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func TestFetchSeriesRetriesOnlyWhenUseful(t *testing.T) {
	logs := captureLog(t)
	var calls atomic.Int32
	reply := func(bodies ...string) *httptest.Server {
		calls.Store(0)
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := int(calls.Add(1))
			_, _ = io.WriteString(w, bodies[min(n, len(bodies))-1])
		}))
	}

	srv := reply(`{"Information":"key SECRET hit the rate limit"}`, `{"Time Series (Daily)":{"2026-01-02":{"4. close":"10.6"}}}`)
	if s := testMarket(srv.URL).fetchSeries(context.Background(), "SPY"); s["2026-01-02"] != 10.6 || calls.Load() != 2 {
		t.Errorf("throttled: series=%v calls=%d", s, calls.Load())
	}
	srv.Close()

	srv = reply(`{"Error Message":"Invalid API call"}`)
	if s := testMarket(srv.URL).fetchSeries(context.Background(), "SPY"); s != nil || calls.Load() != 1 {
		t.Errorf("permanent error: series=%v calls=%d", s, calls.Load())
	}
	url := srv.URL
	srv.Close()

	if s := testMarket(url).fetchSeries(context.Background(), "BTC"); s != nil { // connection refused
		t.Error("expected nil")
	}
	if strings.Contains(logs.String(), "SECRET") || !strings.Contains(logs.String(), "refused") {
		t.Errorf("API key leaked or error missing:\n%s", logs)
	}
}

func TestMarketRequestsAreSpaced(t *testing.T) {
	var last atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now().UnixMilli()
		if prev := last.Swap(now); prev != 0 && now-prev < 45 {
			t.Errorf("requests only %dms apart", now-prev)
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	c := testMarket(srv.URL)
	c.spacing = 50 * time.Millisecond
	captureLog(t)
	done := make(chan struct{})
	for range 4 {
		go func() { c.fetchSeries(context.Background(), "SPY"); done <- struct{}{} }()
	}
	for range 4 {
		<-done
	}
}

// TestDailyCheck runs the whole flow against a real Postgres and mocked APIs.
// Set TEST_DATABASE_URL to a disposable database: the test deletes every row.
func TestDailyCheck(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := openStore(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer store.pool.Close()
	if _, err := store.pool.Exec(ctx, `DELETE FROM "pulse"`); err != nil {
		t.Fatal(err)
	}

	var geminiCalls, marketDown atomic.Int32
	marketDown.Store(1)
	mux := http.NewServeMux()
	news := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"articles":[{"title":"T <b> & é","description":null,"n":1}]}`)
	}
	mux.HandleFunc("/news", news)
	mux.HandleFunc("/gnews", news)
	mux.HandleFunc("/market", func(w http.ResponseWriter, r *http.Request) {
		if marketDown.Load() == 1 {
			_, _ = io.WriteString(w, `{"Error Message":"down"}`)
			return
		}
		_, _ = io.WriteString(w, `{"Time Series (Daily)":{"2020-01-01":{"4. close":"10.5"}},
			"Time Series (Digital Currency Daily)":{"2020-01-01":{"4. close":"99.4"}}}`)
	})
	mux.HandleFunc("/gemini", func(w http.ResponseWriter, r *http.Request) {
		if geminiCalls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"{\"status\":\"Bad\",\"score\":2.5,\"rationale\":\"r\"}"}]}}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s := newPulseService(store, testMarket(srv.URL+"/market"), "n", "g", "m")
	s.newsURL, s.gnewsURL, s.geminiURL = srv.URL+"/news", srv.URL+"/gnews", srv.URL+"/gemini"
	s.geminiRetryDelay = time.Millisecond
	handler := newHandler(store, s, "http://localhost:8100", "3001")
	call := func(method, path, body, from string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = from
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	expect := func(code int, body string, wantCode int, want string) {
		t.Helper()
		if code != wantCode || !strings.Contains(body, want) {
			t.Errorf("got %d %s, want %d containing %s", code, body, wantCode, want)
		}
	}
	const trigger, local = "/api/pulse/trigger-check", "127.0.0.1:1"

	code, body := call("POST", trigger, "", "10.0.0.5:1")
	expect(code, body, 403, "only accessible from localhost")

	code, body = call("POST", trigger, `{"date":"2026-01-04"}`, local)
	expect(code, body, 200, `{"status":"Bad","score":2.5}`)
	if geminiCalls.Load() != 3 {
		t.Errorf("Gemini calls = %d, want 3", geminiCalls.Load())
	}

	details := "/api/pulse/details/2026-01-04"
	code, body = call("GET", details, "", local)
	expect(code, body, 200, `"title":"T <b> & é"`)
	expect(code, body, 200, `"sp500":null,"gold":null,"qqq":null,"bitcoin":null`)

	// A second run keeps the analysis and fills the market gaps.
	marketDown.Store(0)
	code, body = call("POST", trigger, `{"date":"2026-01-04"}`, "[::1]:1")
	expect(code, body, 200, `{"status":"Bad","score":2.5,"message":"Entry already exists"}`)
	code, body = call("GET", details, "", local)
	expect(code, body, 200, `"sp500":11,"gold":11,"qqq":11,"bitcoin":99`)

	// Today (NewsAPI) with a partial gap: backfill fills it and keeps existing values.
	code, body = call("POST", trigger, "", local)
	expect(code, body, 200, `"status":"Bad"`)
	if _, err := store.pool.Exec(ctx, `UPDATE "pulse" SET "gold"=NULL, "sp500"=7`); err != nil {
		t.Fatal(err)
	}
	if err := backfillMarket(ctx, store, s.market); err != nil {
		t.Fatal(err)
	}
	code, body = call("GET", "/api/pulse/last-7-days", "", local)
	expect(code, body, 200, `"sp500":7,"gold":11,"qqq":11,"bitcoin":99`)

	// History has the market prices but not the large fields.
	code, body = call("GET", "/api/pulse/history?start=2026-01-04&end=2026-01-04", "", local)
	expect(code, body, 200, `[{"date":"2026-01-04T00:00:00.000Z","status":"Bad","score":2.5,"sp500":7,"gold":null,"qqq":11,"bitcoin":99}]`)

	// All 7 days before today are included, even though now is later than midnight.
	if _, err := store.pool.Exec(ctx, `UPDATE "pulse" SET "date"=$1 WHERE "date"='2026-01-04'`, startOfDay(time.Now()).AddDate(0, 0, -7)); err != nil {
		t.Fatal(err)
	}
	code, body = call("GET", "/api/pulse/last-7-days", "", local)
	expect(code, body, 200, startOfDay(time.Now()).AddDate(0, 0, -7).Format("2006-01-02"))

	// Older days are left out, whatever the query asks for.
	if _, err := store.pool.Exec(ctx, `UPDATE "pulse" SET "date"=$1 WHERE "date"=$2`,
		startOfDay(time.Now()).AddDate(0, 0, -8), startOfDay(time.Now()).AddDate(0, 0, -7)); err != nil {
		t.Fatal(err)
	}
	code, body = call("GET", "/api/pulse/last-7-days?days=365", "", local)
	expect(code, body, 200, startOfDay(time.Now()).Format("2006-01-02"))
	if old := startOfDay(time.Now()).AddDate(0, 0, -8).Format(`"date":"2006-01-02`); strings.Contains(body, old) {
		t.Errorf("last-7-days includes a day from 8 days ago: %s", body)
	}
}
