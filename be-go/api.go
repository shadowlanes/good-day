package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"math"
	"math/big"
	"mime"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed openapi.json
var openAPISpec string

//go:embed swagger.html
var swaggerPage []byte

const maxBody = 100 << 10 // Express's default JSON limit

type api struct {
	store   *Store
	service *PulseService
}

func newHandler(store *Store, service *PulseService, frontendURL, port string) http.Handler {
	a := &api{store, service}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", a.health)
	mux.HandleFunc("GET /api/pulse/history", a.history)
	mux.HandleFunc("GET /api/pulse/metrics", a.metrics)
	mux.HandleFunc("GET /api/pulse/last-7-days", a.lastDays)
	mux.HandleFunc("GET /api/pulse/details/{date}", a.details)
	mux.HandleFunc("POST /api/pulse/trigger-check", a.triggerCheck)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		htmlError(w, http.StatusNotFound, "Cannot "+r.Method+" "+strings.SplitN(r.RequestURI, "?", 2)[0])
	})

	spec := []byte(strings.ReplaceAll(openAPISpec, "{{PORT}}", port))
	root := http.NewServeMux()
	root.Handle("GET /api-docs", http.RedirectHandler("/api-docs/", http.StatusMovedPermanently))
	root.HandleFunc("GET /api-docs/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(swaggerPage)
	})
	root.HandleFunc("GET /api-docs/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(spec)
	})
	root.Handle("/", cors(frontendURL, ignoreTrailingSlash(mux)))
	return root
}

// ignoreTrailingSlash serves /path/ like /path, as Express does.
func ignoreTrailingSlash(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if trimmed := strings.TrimSuffix(r.URL.Path, "/"); trimmed != "" && trimmed != r.URL.Path {
			r = r.Clone(r.Context())
			r.URL.Path, r.URL.RawPath = trimmed, ""
		}
		next.ServeHTTP(w, r)
	})
}

// cors reproduces the Node cors package with a fixed origin and credentials on.
func cors(origin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if origin == "" {
			h.Set("Access-Control-Allow-Origin", "*")
		} else {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Vary", "Origin")
		}
		h.Set("Access-Control-Allow-Credentials", "true")
		if r.Method != http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		h.Set("Access-Control-Allow-Methods", "GET,HEAD,PUT,PATCH,POST,DELETE")
		if origin == "" {
			h.Set("Vary", "Access-Control-Request-Headers")
		} else {
			h.Set("Vary", "Origin, Access-Control-Request-Headers")
		}
		if requested := r.Header.Get("Access-Control-Request-Headers"); requested != "" {
			h.Set("Access-Control-Allow-Headers", requested)
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, r, http.StatusOK, struct {
		Status    string `json:"status"`
		Timestamp jsTime `json:"timestamp"`
	}{"ok", jsTime{time.Now()}})
}

func (a *api) history(w http.ResponseWriter, r *http.Request) {
	const message = "Failed to fetch pulse history"
	var bounds [2]*time.Time
	for i, name := range []string{"start", "end"} {
		if v := r.URL.Query().Get(name); v != "" {
			t, err := parseJSDate(v)
			if err != nil {
				writeError(w, r, http.StatusInternalServerError, message)
				return
			}
			bounds[i] = &t
		}
	}
	pulses, err := a.store.summaries(r.Context(), bounds[0], bounds[1])
	if err != nil {
		fail(w, r, message, err)
		return
	}
	writeJSON(w, r, http.StatusOK, pulses)
}

type periodMetrics struct {
	Steady       int     `json:"steady"`
	Distressed   int     `json:"distressed"`
	Percentage   int     `json:"percentage"`
	AverageScore float64 `json:"averageScore"`
}

func calculateMetrics(pulses []PulseSummary) (m periodMetrics) {
	if len(pulses) == 0 {
		return
	}
	sum := 0.0
	for _, p := range pulses {
		sum += p.Score
		switch p.Status {
		case "Good":
			m.Steady++
		case "Bad":
			m.Distressed++
		}
	}
	n := float64(len(pulses))
	m.Percentage = int(math.Round(float64(m.Steady) / n * 100))
	m.AverageScore = toFixed1(sum / n)
	return
}

// toFixed1 is Number(v.toFixed(1)) for v >= 0. JavaScript rounds exact ties up
// (4.25 -> 4.3) where strconv rounds them to even, so the tie is decided exactly.
func toFixed1(v float64) float64 {
	r := new(big.Rat).SetFloat64(v)
	if r == nil {
		return v
	}
	r.Mul(r, big.NewRat(10, 1)).Add(r, big.NewRat(1, 2))
	tenths, _ := new(big.Rat).SetFrac(new(big.Int).Quo(r.Num(), r.Denom()), big.NewInt(10)).Float64()
	return tenths
}

func (a *api) metrics(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	since30, since7 := now.AddDate(0, 0, -30), now.AddDate(0, 0, -7)
	month, err := a.store.summaries(r.Context(), &since30, nil)
	if err != nil {
		fail(w, r, "Failed to calculate metrics", err)
		return
	}
	week := month // sorted by date, so the last 7 days are a suffix
	for len(week) > 0 && week[0].Date.Before(since7) {
		week = week[1:]
	}
	writeJSON(w, r, http.StatusOK, struct {
		Last7  periodMetrics `json:"last7"`
		Last30 periodMetrics `json:"last30"`
	}{calculateMetrics(week), calculateMetrics(month)})
}

var leadingInt = regexp.MustCompile(`^\s*\+?(\d+)`) // what parseInt accepts

var allowedDays = []int{7, 30, 90, 180, 365}

func (a *api) lastDays(w http.ResponseWriter, r *http.Request) {
	days := 30
	if m := leadingInt.FindStringSubmatch(r.URL.Query().Get("days")); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && slices.Contains(allowedDays, n) {
			days = n
		}
	}
	pulses, err := a.store.pulsesSince(r.Context(), time.Now().UTC().AddDate(0, 0, -days))
	if err != nil {
		fail(w, r, "Failed to fetch pulse history", err)
		return
	}
	writeJSON(w, r, http.StatusOK, pulses)
}

func (a *api) details(w http.ResponseWriter, r *http.Request) {
	const message = "Failed to fetch pulse details"
	date, err := parseJSDate(r.PathValue("date"))
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, message)
		return
	}
	pulse, err := a.store.pulseByDate(r.Context(), date)
	switch {
	case err != nil:
		fail(w, r, message, err)
	case pulse == nil:
		writeError(w, r, http.StatusNotFound, "Pulse not found")
	default:
		writeJSON(w, r, http.StatusOK, pulse)
	}
}

func (a *api) triggerCheck(w http.ResponseWriter, r *http.Request) {
	dateValue, status := readDate(w, r)
	if status != 0 {
		htmlError(w, status, http.StatusText(status))
		return
	}
	// The socket address only: forwarded headers can be forged.
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip == nil || !(ip.Equal(net.IPv4(127, 0, 0, 1)) || ip.Equal(net.IPv6loopback)) {
		writeError(w, r, http.StatusForbidden, "Forbidden: This endpoint is only accessible from localhost")
		return
	}

	date := time.Now()
	switch v := dateValue.(type) {
	case string:
		if v != "" {
			var err error
			if date, err = parseJSDate(v); err != nil {
				writeError(w, r, http.StatusInternalServerError, "Invalid time value")
				return
			}
		}
	case float64:
		if v != 0 {
			date = time.UnixMilli(int64(v))
		}
	}
	// A dropped client must not abort a check halfway.
	result, err := a.service.runDailyCheck(context.WithoutCancel(r.Context()), date)
	if err != nil {
		fail(w, r, err.Error(), err)
		return
	}
	writeJSON(w, r, http.StatusOK, result)
}

// readDate returns the body's "date" value, or an HTTP status if the body is unusable.
// Like express.json, it ignores bodies that are not sent as JSON.
func readDate(w http.ResponseWriter, r *http.Request) (any, int) {
	if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType != "application/json" {
		return nil, 0
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, http.StatusRequestEntityTooLarge
		}
		return nil, http.StatusBadRequest
	}
	if len(body) == 0 {
		return nil, 0
	}
	var value any
	if json.Unmarshal(body, &value) != nil {
		return nil, http.StatusBadRequest
	}
	switch v := value.(type) {
	case map[string]any:
		return v["date"], 0
	case []any:
		return nil, 0
	}
	return nil, http.StatusBadRequest
}

// parseJSDate covers the formats of JavaScript's new Date(string) that are
// plausible here. Times without a zone are UTC, as in the Node container.
func parseJSDate(s string) (time.Time, error) {
	for _, layout := range []string{
		"2006-01-02", "2006-01", "2006",
		time.RFC3339Nano, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05", "2006-01-02T15:04",
		"2006-1-2", "2006/1/2", "1/2/2006",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("invalid date")
}

func fail(w http.ResponseWriter, r *http.Request, message string, err error) {
	log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	writeError(w, r, http.StatusInternalServerError, message)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, message string) {
	writeJSON(w, r, status, struct {
		Error string `json:"error"`
	}{message})
}

// writeJSON matches Express's res.json, including its weak ETag and 304 replies.
func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		log.Printf("Encoding response: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	body := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	sum := sha1.Sum(body)
	etag := fmt.Sprintf(`W/"%x-%s"`, len(body), base64.StdEncoding.EncodeToString(sum[:])[:27])

	h := w.Header()
	h.Set("ETag", etag)
	if status == http.StatusOK && (r.Method == http.MethodGet || r.Method == http.MethodHead) && isFresh(r, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func isFresh(r *http.Request, etag string) bool {
	if strings.Contains(r.Header.Get("Cache-Control"), "no-cache") {
		return false
	}
	for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || (candidate != "" && strings.TrimPrefix(candidate, "W/") == strings.TrimPrefix(etag, "W/")) {
			return true
		}
	}
	return false
}

// htmlError matches the error page of Express, without its stack traces.
func htmlError(w http.ResponseWriter, status int, message string) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<title>Error</title>\n</head>\n<body>\n<pre>%s</pre>\n</body>\n</html>\n", html.EscapeString(message))
}
