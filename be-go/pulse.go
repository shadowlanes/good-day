package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed system_prompt.txt
var systemPrompt string

const (
	geminiAttempts = 5
	maxHeadlines   = 10
	maxPerEvent    = 2
	maxDomestic    = 2
)

var errDailyQuota = errors.New("the Gemini quota for today is used up")

type PulseService struct {
	store                *Store
	market               *marketClient
	geminiKey, geminiURL string
	wikipediaURL         string
	feeds                []feed
	geminiRetryDelay     time.Duration
}

func newPulseService(store *Store, market *marketClient, geminiKey string) *PulseService {
	return &PulseService{
		store: store, market: market, geminiKey: geminiKey,
		geminiURL:        "https://generativelanguage.googleapis.com/v1beta/models/gemini-flash-lite-latest:generateContent",
		wikipediaURL:     wikipediaURL,
		feeds:            worldFeeds,
		geminiRetryDelay: 2 * time.Second,
	}
}

// Baseline is the raw rating of a normal day and how much days vary around it.
type Baseline struct{ Mean, SD float64 }

// defaultBaseline comes from a 30-day dry run. "pulse rescore -apply" replaces it with one
// measured over every stored day.
var defaultBaseline = Baseline{Mean: -1.256, SD: 0.516}

// score maps a raw rating to 0-10, where 5 is a normal day and 2 points are one standard deviation.
func (b Baseline) score(raw float64) float64 {
	return toFixed1(min(10, max(0, 5+2*(raw-b.Mean)/b.SD)))
}

func statusFor(score float64) string {
	if score >= 5 {
		return "Good"
	}
	return "Bad"
}

// DayRating is the model's work for one day, before calibration.
type DayRating struct {
	Headlines []Article `json:"headlines"`
	Rationale string    `json:"rationale"`
}

// raw is the average impact, weighted by reach, from -5 to 5.
func (d DayRating) raw() float64 {
	sum, weight := 0, 0
	for _, a := range d.Headlines {
		sum += a.Impact * a.Reach
		weight += a.Reach
	}
	if weight == 0 {
		return math.NaN()
	}
	return float64(sum) / float64(weight)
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
			slog.Info("Filled missing market data", "date", day)
		}
		slog.Info("Pulse entry exists", "date", day)
		return &CheckResult{existing.Status, existing.Score, "Entry already exists"}, nil
	}

	slog.Info("Running daily pulse check", "date", day)
	marketCtx, cancel := context.WithCancel(ctx)
	defer cancel() // stop spending quota if the news fetch fails
	marketDone := make(chan Market, 1)
	go func() { marketDone <- s.market.fillGaps(marketCtx, date, Market{}) }()

	candidates, err := s.candidates(ctx, date)
	if err != nil {
		return nil, fmt.Errorf("fetching news: %w", err)
	}
	slog.Info("Found candidate headlines", "count", len(candidates))

	rating, err := s.rateDay(ctx, candidates)
	if err != nil {
		return nil, fmt.Errorf("analyzing pulse: %w", err)
	}
	baseline, err := s.store.baseline(ctx)
	if err != nil {
		return nil, err
	}
	score := baseline.score(rating.raw())
	result := &CheckResult{Status: statusFor(score), Score: score}
	if err := s.store.savePulse(ctx, date, *result, rating, <-marketDone); err != nil {
		return nil, err
	}
	slog.Info("Pulse check complete", "date", day, "status", result.Status, "score", result.Score)
	return result, nil
}

// collectNews adds the current feed items to the pool that the daily check picks from.
// Some feeds only go back a few hours, so this has to run several times a day.
func (s *PulseService) collectNews(ctx context.Context) error {
	articles := fetchFeeds(ctx, s.feeds)
	slog.Info("Collected feed items", "count", len(articles))
	return s.store.addNews(ctx, articles)
}

// candidates returns the day's news. Past days come from Wikipedia. Its page for today is
// only partly written when the daily check runs, so feed items complete it.
func (s *PulseService) candidates(ctx context.Context, date time.Time) ([]Article, error) {
	today := date.Equal(startOfDay(time.Now()))
	days, err := fetchWikipedia(ctx, s.wikipediaURL, []time.Time{date})
	articles := days[date]
	if today {
		if err != nil {
			slog.Warn("Wikipedia failed, using feeds only", "err", err)
		}
		if err := s.collectNews(ctx); err != nil {
			return nil, err
		}
		items, err := s.store.newsOn(ctx, date)
		if err != nil {
			return nil, err
		}
		articles = shortlist(articles, items)
	} else if err != nil {
		return nil, err
	}
	if len(articles) == 0 {
		return nil, fmt.Errorf("no news found for %s", date.Format(time.DateOnly))
	}
	return articles, nil
}

func buildPrompt(articles []Article) string {
	var b strings.Builder
	for i, a := range articles {
		fmt.Fprintf(&b, "%d. %s", i+1, a.Title)
		if a.Description != "" {
			fmt.Fprintf(&b, " | %s", a.Description)
		}
		fmt.Fprintf(&b, " [%s]\n", a.Source.Name)
	}
	return b.String()
}

type object = map[string]any

var ratingSchema = object{
	"type":             "OBJECT",
	"required":         []string{"stories", "rationale"},
	"propertyOrdering": []string{"stories", "rationale"},
	"properties": object{
		"stories": object{"type": "ARRAY", "items": object{
			"type":             "OBJECT",
			"required":         []string{"item", "event", "domestic", "impact", "reach"},
			"propertyOrdering": []string{"item", "event", "domestic", "impact", "reach"},
			"properties": object{
				"item":     object{"type": "INTEGER"},
				"event":    object{"type": "STRING"},
				"domestic": object{"type": "BOOLEAN"},
				"impact":   object{"type": "INTEGER"},
				"reach":    object{"type": "INTEGER"},
			},
		}},
		"rationale": object{"type": "STRING"},
	},
}

type ratedDay struct {
	Stories []struct {
		Item     int
		Event    string
		Domestic bool
		Impact   int
		Reach    int
	}
	Rationale string
}

// rateDay has the model select and rate the headlines of one day.
func (s *PulseService) rateDay(ctx context.Context, articles []Article) (DayRating, error) {
	payload, err := json.Marshal(object{
		"generationConfig":  object{"temperature": 0, "responseMimeType": "application/json", "responseSchema": ratingSchema},
		"systemInstruction": object{"parts": []object{{"text": systemPrompt}}},
		"contents":          []object{{"role": "user", "parts": []object{{"text": buildPrompt(articles)}}}},
	})
	if err != nil {
		return DayRating{}, err
	}
	for attempt := 1; ; attempt++ {
		text, wait, err := s.callGemini(ctx, payload)
		if err == nil {
			var rating DayRating
			if rating, err = parseRating(text, articles); err == nil {
				return rating, nil
			}
			wait = 0
		} else if wait < 0 {
			return DayRating{}, err
		}
		if attempt == geminiAttempts {
			return DayRating{}, err
		}
		slog.Warn("Gemini attempt failed, retrying", "attempt", attempt, "maxAttempts", geminiAttempts, "err", err)
		if err := sleep(ctx, max(wait, s.geminiRetryDelay<<(attempt-1))); err != nil {
			return DayRating{}, err
		}
	}
}

func parseRating(text string, articles []Article) (DayRating, error) {
	var rated ratedDay
	if err := json.Unmarshal([]byte(text), &rated); err != nil {
		return DayRating{}, fmt.Errorf("invalid rating JSON: %w", err)
	}
	return pickHeadlines(rated, articles)
}

// pickHeadlines applies the limits that the model does not always respect. Domestic stories
// over their limit only fill places that would otherwise stay empty.
func pickHeadlines(r ratedDay, articles []Article) (DayRating, error) {
	var rating DayRating
	position := map[int]int{} // item number -> place in the final list, 0 if left out
	perEvent := map[string]int{}
	domestic := 0
	for _, fill := range []bool{false, true} {
		for _, story := range r.Stories {
			if story.Item < 1 || story.Item > len(articles) {
				return rating, fmt.Errorf("unknown item %d", story.Item)
			}
			if story.Impact < -5 || story.Impact > 5 || story.Reach < 1 || story.Reach > 5 {
				return rating, fmt.Errorf("rating out of range for item %d", story.Item)
			}
			event := strings.ToLower(strings.TrimSpace(story.Event))
			if position[story.Item] != 0 || len(rating.Headlines) == maxHeadlines ||
				(event != "" && perEvent[event] == maxPerEvent) || (story.Domestic && domestic >= maxDomestic && !fill) {
				continue
			}
			perEvent[event]++
			if story.Domestic {
				domestic++
			}
			a := articles[story.Item-1]
			a.Impact, a.Reach = story.Impact, story.Reach
			rating.Headlines = append(rating.Headlines, a)
			position[story.Item] = len(rating.Headlines)
		}
	}
	if len(rating.Headlines) == 0 {
		return rating, errors.New("no headlines were picked")
	}
	if rating.Rationale = renumberCitations(r.Rationale, position); rating.Rationale == "" {
		return rating, errors.New("the rationale is missing")
	}
	return rating, nil
}

var citationRE = regexp.MustCompile(`(?i)\s*\(\s*(?:headlines?|items?)\s+([^)]*)\)`)
var numberRE = regexp.MustCompile(`\d+`)

// renumberCitations turns item numbers into places in the final list, the form the frontend links.
func renumberCitations(text string, position map[int]int) string {
	return strings.TrimSpace(citationRE.ReplaceAllStringFunc(text, func(match string) string {
		var places []string
		for _, n := range numberRE.FindAllString(match, -1) {
			item, _ := strconv.Atoi(n)
			if p := position[item]; p != 0 {
				places = append(places, strconv.Itoa(p))
			}
		}
		if len(places) == 0 {
			return ""
		}
		return " (Headlines " + strings.Join(places, ", ") + ")"
	}))
}

// callGemini returns how long to wait before a retry along with an error; a negative wait
// means that a retry is pointless.
func (s *PulseService) callGemini(ctx context.Context, payload []byte) (text string, wait time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.geminiURL, bytes.NewReader(payload))
	if err != nil {
		return "", -1, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", s.geminiKey)
	// Not httpClient: generation may take longer than its 30s limit.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", 0, withoutURL(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", 0, err
	}

	var data struct {
		Error struct {
			Message string
			Details []struct {
				RetryDelay string
				Violations []struct{ QuotaID string }
			}
		}
		ModelVersion string
		Candidates   []struct {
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
		for _, d := range data.Error.Details {
			for _, v := range d.Violations {
				if strings.Contains(v.QuotaID, "PerDay") {
					return "", -1, fmt.Errorf("%w: %s", errDailyQuota, message)
				}
			}
			if delay, err := time.ParseDuration(d.RetryDelay); err == nil {
				wait = min(delay, 2*time.Minute)
			}
		}
		if code == 408 || code == 409 || code == 429 || code >= 500 {
			return "", wait, errors.New(message)
		}
		return "", -1, errors.New(message)
	}
	if parseErr != nil {
		return "", -1, fmt.Errorf("invalid Gemini response: %w", parseErr)
	}
	if len(data.Candidates) == 0 {
		return "", -1, errors.New("Gemini returned no candidates")
	}
	var b strings.Builder
	for _, p := range data.Candidates[0].Content.Parts {
		if !p.Thought {
			b.WriteString(p.Text)
		}
	}
	slog.Info("Rated by Gemini", "model", data.ModelVersion) // "latest" moves; this shows when scores may shift
	return b.String(), 0, nil
}
