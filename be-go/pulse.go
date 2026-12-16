package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//go:embed system_prompt.txt
var systemPrompt string

const geminiAttempts = 3

type PulseService struct {
	store                        *Store
	market                       *marketClient
	newsKey, gnewsKey, geminiKey string
	newsURL, gnewsURL, geminiURL string
	geminiRetryDelay             time.Duration
}

func newPulseService(store *Store, market *marketClient, newsKey, gnewsKey, geminiKey string) *PulseService {
	return &PulseService{
		store: store, market: market,
		newsKey: newsKey, gnewsKey: gnewsKey, geminiKey: geminiKey,
		newsURL:          "https://newsapi.org/v2/top-headlines",
		gnewsURL:         "https://gnews.io/api/v4/search",
		geminiURL:        "https://generativelanguage.googleapis.com/v1beta/models/gemini-flash-lite-latest:generateContent",
		geminiRetryDelay: time.Second,
	}
}

type Analysis struct {
	Status    string
	Score     float64
	Rationale string
}

type CheckResult struct {
	Status  string  `json:"status"`
	Score   float64 `json:"score"`
	Message string  `json:"message,omitempty"`
}

func (s *PulseService) runDailyCheck(ctx context.Context, at time.Time) (*CheckResult, error) {
	date := startOfDay(at)
	day := date.Format(time.DateOnly)

	existing, err := s.store.pulseByDate(ctx, date)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if found := s.market.fillGaps(ctx, date, existing.Market); found != (Market{}) {
			if err := s.store.updateMarket(ctx, date, found); err != nil {
				return nil, err
			}
			log.Printf("Filled missing market data for %s", day)
		}
		log.Printf("Pulse entry exists for %s.", day)
		return &CheckResult{existing.Status, existing.Score, "Entry already exists"}, nil
	}

	log.Printf("Running Daily Pulse Check for %s...", day)
	marketCtx, cancel := context.WithCancel(ctx)
	defer cancel() // stop spending quota if the news fetch fails
	marketDone := make(chan Market, 1)
	go func() { marketDone <- s.market.fillGaps(marketCtx, date, Market{}) }()

	articles, err := s.extractNews(ctx, date)
	if err != nil {
		log.Printf("Error fetching news: %v", err)
		return nil, err
	}
	market := <-marketDone
	log.Printf("Extracted %d headlines...", len(articles))

	analysis, err := s.analyze(ctx, articles)
	if err != nil {
		log.Printf("Error analyzing pulse: %v", err)
		return nil, err
	}
	headlines, err := json.Marshal(articles)
	if err != nil {
		return nil, err
	}
	if err := s.store.savePulse(ctx, date, analysis, headlines, market); err != nil {
		return nil, err
	}
	log.Printf("Pulse Check Complete: %s (%v)", analysis.Status, analysis.Score)
	return &CheckResult{Status: analysis.Status, Score: analysis.Score}, nil
}

// extractNews returns articles as raw JSON so they are stored exactly as received.
func (s *PulseService) extractNews(ctx context.Context, date time.Time) ([]json.RawMessage, error) {
	today := date.Equal(startOfDay(time.Now()))
	var body []byte
	var err error
	if today {
		body, err = getBody(ctx, s.newsURL, url.Values{
			"language": {"en"}, "pageSize": {"20"}, "category": {"general"}, "apiKey": {s.newsKey},
		})
	} else {
		day := date.Format(time.DateOnly)
		body, err = getBody(ctx, s.gnewsURL, url.Values{
			"q":     {"world OR news OR humanity OR progress"},
			"token": {s.gnewsKey}, "lang": {"en"}, "max": {"20"}, "sortby": {"relevance"},
			"from": {day + "T00:00:00Z"}, "to": {day + "T23:59:59Z"},
		})
	}
	if err != nil {
		return nil, err
	}
	var data struct{ Articles []json.RawMessage }
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, fmt.Errorf("invalid news response: %w", err)
	}
	if data.Articles == nil {
		if today {
			return nil, errors.New("news response has no articles")
		}
		data.Articles = []json.RawMessage{} // stored as [], not null
	}
	return data.Articles, nil
}

func buildPrompt(articles []json.RawMessage) string {
	lines := make([]string, len(articles))
	for i, raw := range articles {
		var a map[string]any
		_ = json.Unmarshal(raw, &a) // a malformed article just has no text
		lines[i] = fmt.Sprintf("%d. %s: %s", i+1, promptText(a, "title"), promptText(a, "description"))
	}
	return "Analyze these 20 headlines from today:\n" + strings.Join(lines, "\n")
}

// promptText keeps the wording of the Node prompt, where absent values print as
// "null" or "undefined".
func promptText(article map[string]any, key string) string {
	v, ok := article[key]
	switch {
	case !ok:
		return "undefined"
	case v == nil:
		return "null"
	}
	return fmt.Sprint(v)
}

func (s *PulseService) analyze(ctx context.Context, articles []json.RawMessage) (Analysis, error) {
	type part struct {
		Text string `json:"text"`
	}
	payload, err := json.Marshal(map[string]any{
		"generationConfig":  map[string]any{"temperature": 0},
		"systemInstruction": map[string]any{"parts": []part{{systemPrompt}}},
		"contents":          []any{map[string]any{"role": "user", "parts": []part{{buildPrompt(articles)}}}},
	})
	if err != nil {
		return Analysis{}, err
	}
	for attempt := 1; ; attempt++ {
		text, retry, err := s.callGemini(ctx, payload)
		if err == nil {
			return parseAnalysis(text)
		}
		if !retry || attempt == geminiAttempts {
			return Analysis{}, err
		}
		log.Printf("Gemini attempt %d/%d failed: %v", attempt, geminiAttempts, err)
		if err := sleep(ctx, s.geminiRetryDelay<<(attempt-1)); err != nil {
			return Analysis{}, err
		}
	}
}

func (s *PulseService) callGemini(ctx context.Context, payload []byte) (text string, retry bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.geminiURL, bytes.NewReader(payload))
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", s.geminiKey)
	// Not httpClient: generation may take longer than its 30s limit.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", true, withoutURL(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", true, err
	}

	var data struct {
		Error      struct{ Message string }
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string
					Thought bool
				}
			}
		}
	}
	parseErr := json.Unmarshal(body, &data)
	if code := resp.StatusCode; code != http.StatusOK {
		message := data.Error.Message
		if message == "" {
			message = fmt.Sprintf("Gemini request failed with status code %d", code)
		}
		return "", code == 408 || code == 409 || code == 429 || code >= 500, errors.New(message)
	}
	if parseErr != nil {
		return "", false, fmt.Errorf("invalid Gemini response: %w", parseErr)
	}
	if len(data.Candidates) == 0 {
		return "", false, errors.New("Gemini returned no candidates")
	}
	var b strings.Builder
	for _, p := range data.Candidates[0].Content.Parts {
		if !p.Thought {
			b.WriteString(p.Text)
		}
	}
	return b.String(), false, nil
}

// parseAnalysis reads the outermost {...} of the reply, which may be wrapped in
// prose or a code fence. Without one it falls back to a keyword check.
func parseAnalysis(text string) (Analysis, error) {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		if strings.Contains(strings.ToLower(text), "good") {
			return Analysis{"Good", 7, text}, nil
		}
		return Analysis{"Bad", 3, text}, nil
	}
	var r struct {
		Status, Rationale *string
		Score             *float64
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &r); err != nil {
		return Analysis{}, fmt.Errorf("invalid analysis JSON: %w", err)
	}
	if r.Status == nil || r.Rationale == nil {
		return Analysis{}, errors.New("analysis is missing status or rationale")
	}
	score := 5.0 // the column default, which Prisma applied to a missing score
	if r.Score != nil {
		score = *r.Score
	}
	return Analysis{*r.Status, score, *r.Rationale}, nil
}
