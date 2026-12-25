package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

func testDay(s string) time.Time { t, _ := parseJSDate(s); return t }

func TestParseRating(t *testing.T) {
	articles := make([]Article, 6)
	for i := range articles {
		articles[i].Title = string(rune('A' + i))
	}
	r, err := parseRating(`{"rationale":"War (Headlines 2, 4), a cure (Item 5) and more (headlines 6).","stories":[
		{"item":2,"event":"War","impact":-3,"reach":3},{"item":1,"event":"war ","impact":-2,"reach":2},
		{"item":4,"event":"War","impact":-5,"reach":5},{"item":2,"event":"Other","impact":-3,"reach":3},
		{"item":5,"event":"Cure","impact":4,"reach":5}]}`, articles)
	if err != nil {
		t.Fatal(err)
	}
	titles := ""
	for _, a := range r.Headlines {
		titles += a.Title
	}
	// D is a third story of the same event, and B is only listed once.
	if titles != "BAE" {
		t.Errorf("picked %q", titles)
	}
	if want := "War (Headlines 1), a cure (Headlines 3) and more."; r.Rationale != want {
		t.Errorf("rationale %q", r.Rationale)
	}
	if raw := r.raw(); raw != 0.7 { // (-9 - 4 + 20) / 10
		t.Errorf("raw = %v", raw)
	}

	for _, in := range []string{
		`{bad}`, `[]`,
		`{"rationale":"r","stories":[]}`,
		`{"rationale":"","stories":[{"item":1,"impact":1,"reach":1}]}`,
		`{"rationale":"r","stories":[{"item":7,"impact":1,"reach":1}]}`,
		`{"rationale":"r","stories":[{"item":1,"impact":6,"reach":1}]}`,
		`{"rationale":"r","stories":[{"item":1,"impact":1,"reach":0}]}`,
	} {
		if _, err := parseRating(in, articles); err == nil {
			t.Errorf("parseRating(%q) was accepted", in)
		}
	}
}

func TestDomesticStoriesOnlyFillGaps(t *testing.T) {
	var day ratedDay
	day.Rationale = "r (Headlines 3, 5)"
	if err := json.Unmarshal([]byte(`[{"item":1,"event":"a","domestic":true,"reach":1},{"item":2,"event":"b","domestic":true,"reach":1},
		{"item":3,"event":"c","domestic":true,"reach":1},{"item":4,"event":"d","reach":1},{"item":5,"event":"e","reach":1}]`), &day.Stories); err != nil {
		t.Fatal(err)
	}
	got, err := pickHeadlines(day, make([]Article, 5))
	if err != nil || len(got.Headlines) != 5 || got.Rationale != "r (Headlines 5, 4)" {
		t.Errorf("%+v %v", got, err)
	}
}

func TestBaseline(t *testing.T) {
	b, err := measureBaseline([]float64{-2, -1, -3, -2})
	if err != nil || b.Mean != -2 {
		t.Fatalf("%+v %v", b, err)
	}
	for raw, want := range map[float64]float64{-2: 5, -2 + b.SD: 7, -2 - b.SD: 3, 5: 10, -5: 0} {
		if got := b.score(raw); got != want {
			t.Errorf("score(%v) = %v, want %v", raw, got, want)
		}
	}
	if _, err := measureBaseline([]float64{1, 1}); err == nil {
		t.Error("a baseline without variation was accepted")
	}
}

func TestParseFeed(t *testing.T) {
	for name, body := range map[string]string{
		"RSS": `<rss><channel><title>Feed</title><item><title><![CDATA[A &amp; B]]></title><link>https://x/1</link>
			<description>&lt;p&gt;Some  text&lt;/p&gt;</description><pubDate>Fri, 25 Dec 2026 11:00:02 EST</pubDate></item>
			<item><title>No date</title><link>https://x/2</link></item></channel></rss>`,
		"RDF": `<rdf:RDF xmlns:rdf="r" xmlns="p" xmlns:dc="d"><item rdf:about="x"><title>A &amp; B</title><link>https://x/1</link>
			<description>Some text</description><dc:date>2026-12-25T16:00:02Z</dc:date></item></rdf:RDF>`,
	} {
		got, err := parseFeed([]byte(body), "S")
		if err != nil || len(got) != 1 {
			t.Errorf("%s: %+v %v", name, got, err)
			continue
		}
		want := Article{Title: "A & B", URL: "https://x/1", Description: "Some text", Source: Source{"S"},
			PublishedAt: jsTime{time.Date(2026, 12, 25, 16, 0, 2, 0, time.UTC)}}
		if got[0] != want {
			t.Errorf("%s: got %+v", name, got[0])
		}
	}
}

func TestShortlist(t *testing.T) {
	a := func(source, title string, rank int) Article {
		return Article{Title: title, Source: Source{source}, rank: rank}
	}
	articles := []Article{
		a("A", "Local story about nothing much", 0),
		a("A", "Floods kill at least 115 people in Kinshasa", 9),
		a("B", "Kinshasa floods: 115 killed after heavy rain", 5),
		a("C", "Vaccine against malaria protects millions", 0),
	}
	for i := range 30 {
		articles = append(articles, a("B", fmt.Sprintf("Filler%d item%d", i, i), 10+i))
	}
	got := shortlist([]Article{a("Wiki", "A new malaria vaccine protects children in Ghana.", 0)}, articles)
	if len(got) != maxCandidates || got[0].Source.Name != "Wiki" || got[1].rank != 5 || got[2].Source.Name != "A" || got[3].rank != 10 {
		t.Errorf("got %+v", got)
	}
}

func TestParseCurrentEvents(t *testing.T) {
	got := parseCurrentEvents(`{{Current events|content=
<!-- hidden -->
'''Armed conflicts'''
*[[Middle Eastern crisis (2023–present)|Middle Eastern crisis]]
**[[Gaza war]]
***At least six are killed by [[Israel]]i strikes. [https://a/1 (Al Jazeera)] [https://a/2 (Reuters)]
*Sailors aboard {{USS|George H. W. Bush||6}} arrive. [https://b/1 (''Arab News'')]
'''Science'''
*A probe lands. [https://c/1 (AP)]
*No source here.
}}`, testDay("2026-04-15"))
	want := [][4]string{
		{"At least six are killed by Israeli strikes.", "https://a/1", "Middle Eastern crisis / Gaza war", "Al Jazeera"},
		{"Sailors aboard USS George H. W. Bush arrive.", "https://b/1", "", "Arab News"},
		{"A probe lands.", "https://c/1", "", "AP"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, a := range got {
		if g := [4]string{a.Title, a.URL, a.Description, a.Source.Name}; g != want[i] {
			t.Errorf("got %q, want %q", g, want[i])
		}
	}
}

func TestDailyQuotaIsNotRetried(t *testing.T) {
	captureLog(t)
	calls, body := 0, `{"error":{"message":"slow down","details":[{"violations":[{"quotaId":"PerMinute"}]},{"retryDelay":"0.001s"}]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	s := newPulseService(nil, nil, "k")
	s.geminiURL, s.geminiRetryDelay = srv.URL, time.Millisecond
	if _, err := s.rateDay(context.Background(), nil); err == nil || calls != geminiAttempts {
		t.Errorf("per-minute limit: calls=%d err=%v", calls, err)
	}
	calls, body = 0, strings.Replace(body, "PerMinute", "GenerateRequestsPerDayPerProject", 1)
	if _, err := s.rateDay(context.Background(), nil); !errors.Is(err, errDailyQuota) || calls != 1 {
		t.Errorf("daily limit: calls=%d err=%v", calls, err)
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
	got := buildPrompt([]Article{{Title: "A & B <x>", Description: "d", Source: Source{"S"}}, {Title: "C", Source: Source{"T"}}})
	if want := "1. A & B <x> | d [S]\n2. C [T]\n"; got != want {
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
	slog.SetDefault(newLogger(&buf))
	t.Cleanup(func() { slog.SetDefault(newLogger(os.Stderr)) })
	return &buf
}

func TestLogFailureLevel(t *testing.T) {
	for want, err := range map[string]error{
		"ERROR": errors.New("boom"),
		"WARN":  fmt.Errorf("fetching news: %w", context.Canceled),
	} {
		logs := captureLog(t)
		logFailure("Check failed", err, "date", "2026-01-04")
		var line map[string]any
		if json.Unmarshal(logs.Bytes(), &line) != nil || line["level"] != want || line["err"] != err.Error() || line["date"] != "2026-01-04" {
			t.Errorf("want level %s, got %s", want, logs)
		}
	}
}

func TestInvalidDatesAreBadRequests(t *testing.T) {
	handler := newHandler(nil, nil, "", "3001")
	for _, target := range []string{"GET /api/pulse/history?start=nope", "GET /api/pulse/details/nope", "POST /api/pulse/trigger-check"} {
		method, path, _ := strings.Cut(target, " ")
		r := httptest.NewRequest(method, path, strings.NewReader(`{"date":"nope"}`))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest || w.Body.String() != `{"error":"Invalid date"}` {
			t.Errorf("%s = %d %s", target, w.Code, w.Body)
		}
	}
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
	if _, err := store.pool.Exec(ctx, `TRUNCATE "pulse", "news_item", "baseline"`); err != nil {
		t.Fatal(err)
	}

	var geminiCalls, marketDown atomic.Int32
	marketDown.Store(1)
	mux := http.NewServeMux()
	mux.HandleFunc("/feed", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<rss><channel><item><title>Feed story</title><link>https://x/1</link><pubDate>%s</pubDate></item>
			<item><title>Old story</title><link>https://x/2</link><pubDate>Mon, 05 Jan 2026 10:00:00 GMT</pubDate></item></channel></rss>`,
			startOfDay(time.Now()).Format(time.RFC1123Z))
	})
	mux.HandleFunc("/wiki", func(w http.ResponseWriter, r *http.Request) {
		pages := []object{}
		for _, title := range strings.Split(r.URL.Query().Get("titles"), "|") {
			pages = append(pages, object{"title": title, "revisions": []object{{"slots": object{"main": object{
				"content": "*T <b> & é [https://w/1 (AP)]\n*Second [https://w/2 (AP)]"}}}}})
		}
		_ = json.NewEncoder(w).Encode(object{"query": object{"pages": pages}})
	})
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
		// The first rating is -4, then -4, -4, -2, 0 so that rescored days differ.
		text, _ := json.Marshal(object{"rationale": "r (Headlines 1)", "stories": []object{
			{"item": 1, "event": "e", "impact": -4 + 2*max(0, int(geminiCalls.Load())-5), "reach": 2}}})
		_ = json.NewEncoder(w).Encode(object{"candidates": []object{{"content": object{"parts": []object{{"text": string(text)}}}}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s := newPulseService(store, testMarket(srv.URL+"/market"), "m")
	s.feeds, s.wikipediaURL, s.geminiURL = []feed{{"F", srv.URL + "/feed"}}, srv.URL+"/wiki", srv.URL+"/gemini"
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
	// Raw ratings are -4 for a day's first story, so this day scores 1.
	if _, err := store.pool.Exec(ctx, `INSERT INTO "baseline" VALUES (-2, 1)`); err != nil {
		t.Fatal(err)
	}
	const trigger, local = "/api/pulse/trigger-check", "127.0.0.1:1"

	code, body := call("POST", trigger, "", "10.0.0.5:1")
	expect(code, body, 403, "only accessible from localhost")

	code, body = call("POST", trigger, `{"date":"2026-01-04"}`, local)
	expect(code, body, 200, `{"status":"Bad","score":1}`)
	if geminiCalls.Load() != 3 {
		t.Errorf("Gemini calls = %d, want 3", geminiCalls.Load())
	}

	details := "/api/pulse/details/2026-01-04"
	code, body = call("GET", details, "", local)
	expect(code, body, 200, `"title":"T & é"`)
	expect(code, body, 200, `"sp500":null,"gold":null,"qqq":null,"bitcoin":null`)

	// A second run keeps the analysis and fills the market gaps.
	marketDown.Store(0)
	code, body = call("POST", trigger, `{"date":"2026-01-04"}`, "[::1]:1")
	expect(code, body, 200, `{"status":"Bad","score":1,"message":"Entry already exists"}`)
	code, body = call("GET", details, "", local)
	expect(code, body, 200, `"sp500":11,"gold":11,"qqq":11,"bitcoin":99`)

	// Today (feeds) with a partial gap: backfill fills it and keeps existing values.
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
	expect(code, body, 200, `[{"date":"2026-01-04T00:00:00.000Z","status":"Bad","score":1,"sp500":7,"gold":null,"qqq":11,"bitcoin":99}]`)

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

	if got, err := store.newsOn(ctx, startOfDay(time.Now())); err != nil || len(got) != 1 || got[0].Title != "Feed story" {
		t.Errorf("collected news: %+v %v", got, err)
	}

	// Rescoring: rows from the old pipeline have headlines without ratings.
	if _, err := store.pool.Exec(ctx, `TRUNCATE "pulse"`); err != nil {
		t.Fatal(err)
	}
	for _, day := range []string{"2026-02-01", "2026-02-02", "2026-02-03"} {
		if _, err := store.pool.Exec(ctx, `INSERT INTO "pulse" ("id","date","status","score","headlines","rationale","gold","updatedAt")
			VALUES ($1,$2,'Bad',2.2,'[{"title":"old"}]','old',7,now())`, day, testDay(day)); err != nil {
			t.Fatal(err)
		}
	}
	day2 := "/api/pulse/details/2026-02-02"
	if err := runRescore(ctx, s, []string{"-apply"}); err == nil {
		t.Error("applied without ratings")
	}
	if err := runRescore(ctx, s, []string{"-max-days", "0"}); err != nil {
		t.Fatal(err)
	}
	if days, err := store.unratedDays(ctx); err != nil || len(days) != 3 {
		t.Errorf("unrated: %v %v", days, err)
	}
	if err := runRescore(ctx, s, nil); err != nil {
		t.Fatal(err)
	}
	code, body = call("GET", day2, "", local)
	expect(code, body, 200, `"score":2.2,"headlines":[{"title":"old"}]`) // the site has not changed yet
	for range 2 {                                                        // applying again changes nothing
		if err := runRescore(ctx, s, []string{"-apply"}); err != nil {
			t.Fatal(err)
		}
		code, body = call("GET", day2, "", local)
		expect(code, body, 200, `"status":"Good","score":5,`) // the middle one of -4, -2, 0
		expect(code, body, 200, `"gold":7`)
	}
	var previous string
	if err := store.pool.QueryRow(ctx, `SELECT "previous"::text FROM "pulse" WHERE "id"='2026-02-02'`).Scan(&previous); err != nil ||
		!strings.Contains(previous, `"score": 2.2`) || !strings.Contains(previous, `"old"`) {
		t.Errorf("previous = %s, %v", previous, err)
	}
	if b, err := store.baseline(ctx); err != nil || b.Mean != -2 {
		t.Errorf("baseline = %+v %v", b, err)
	}
}
