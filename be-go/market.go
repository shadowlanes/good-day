package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const alphaVantageAttempts = 3

var throttledPattern = regexp.MustCompile(`(?i)rate limit|standard api|premium|thank you for using`)

// marketFields maps each Market field to its Alpha Vantage symbol.
var marketFields = []struct {
	name, symbol string
	value        func(*Market) **float64
}{
	{"sp500", "SPY", func(m *Market) **float64 { return &m.SP500 }},
	{"gold", "GLD", func(m *Market) **float64 { return &m.Gold }},
	{"qqq", "QQQ", func(m *Market) **float64 { return &m.QQQ }},
	{"bitcoin", "BTC", func(m *Market) **float64 { return &m.Bitcoin }},
}

// series maps YYYY-MM-DD to a closing price.
type series map[string]float64

// marketClient sends one Alpha Vantage request at a time, spaced for the free
// tier's limit of 1 per second. Share one instance across all callers.
type marketClient struct {
	apiKey     string
	baseURL    string
	spacing    time.Duration
	retryDelay time.Duration
	turn       sync.Mutex
}

func newMarketClient(apiKey string) *marketClient {
	return &marketClient{
		apiKey:     apiKey,
		baseURL:    "https://www.alphavantage.co/query",
		spacing:    1500 * time.Millisecond,
		retryDelay: 5 * time.Second,
	}
}

func (c *marketClient) get(ctx context.Context, params url.Values) ([]byte, error) {
	c.turn.Lock()
	// The next caller's turn starts one spacing after this request ends.
	defer func() { time.AfterFunc(c.spacing, c.turn.Unlock) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return getBody(ctx, c.baseURL, params)
}

// fetchSeries returns nil when the data is unavailable; failures are logged, not returned.
func (c *marketClient) fetchSeries(ctx context.Context, symbol string) series {
	if c.apiKey == "" {
		log.Printf("ALPHA_VANTAGE_API_KEY is not defined, skipping %s fetch", symbol)
		return nil
	}
	params := url.Values{"symbol": {symbol}, "apikey": {c.apiKey}}
	seriesKey := "Time Series (Daily)"
	if symbol == "BTC" {
		params.Set("function", "DIGITAL_CURRENCY_DAILY")
		params.Set("market", "USD")
		seriesKey = "Time Series (Digital Currency Daily)"
	} else {
		params.Set("function", "TIME_SERIES_DAILY")
		params.Set("outputsize", "compact")
	}

	for attempt := 1; attempt <= alphaVantageAttempts; attempt++ {
		body, err := c.get(ctx, params)
		if err == nil {
			out, message := parseSeries(body, seriesKey)
			if out != nil {
				return out
			}
			throttled := throttledPattern.MatchString(message)
			// Alpha Vantage quotes the key back in some of its messages.
			log.Printf("Alpha Vantage returned no time series for %s (throttled=%t), attempt %d/%d: %s",
				symbol, throttled, attempt, alphaVantageAttempts, strings.ReplaceAll(message, c.apiKey, "***"))
			if !throttled {
				return nil
			}
		} else {
			log.Printf("Error fetching %s data, attempt %d/%d: %v", symbol, attempt, alphaVantageAttempts, err)
		}
		if attempt < alphaVantageAttempts && sleep(ctx, c.retryDelay*time.Duration(attempt)) != nil {
			return nil
		}
	}
	return nil
}

// parseSeries returns the series, or nil and the API's explanation.
func parseSeries(body []byte, seriesKey string) (series, string) {
	var data map[string]json.RawMessage
	_ = json.Unmarshal(body, &data) // a non-object body falls through to the message below

	var days map[string]map[string]string
	if err := json.Unmarshal(data[seriesKey], &days); err == nil && days != nil {
		out := make(series, len(days))
		for day, values := range days {
			raw, ok := values["4a. close (USD)"]
			if !ok {
				raw = values["4. close"]
			}
			if v, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
				out[day] = v
			}
		}
		return out, ""
	}
	for _, key := range []string{"Note", "Information"} {
		var message string
		if json.Unmarshal(data[key], &message) == nil && message != "" {
			return nil, message
		}
	}
	return nil, string(body[:min(len(body), 200)])
}

// pickClose returns the rounded close for the date, or for the latest earlier one.
func (s series) pickClose(date time.Time) *float64 {
	target, best := date.UTC().Format(time.DateOnly), ""
	for day := range s {
		if day <= target && day > best {
			best = day
		}
	}
	if best == "" {
		return nil
	}
	v := math.Round(s[best])
	return &v
}

// fillGaps fetches a close for every nil field of have. It returns only the new values.
func (c *marketClient) fillGaps(ctx context.Context, date time.Time, have Market) (found Market) {
	for _, f := range marketFields {
		if *f.value(&have) == nil {
			*f.value(&found) = c.fetchSeries(ctx, f.symbol).pickClose(date)
		}
	}
	return found
}

// backfillMarket fills missing market values in the last 90 days.
func backfillMarket(ctx context.Context, store *Store, client *marketClient) error {
	rows, err := store.marketGapsSince(ctx, startOfDay(time.Now()).AddDate(0, 0, -90))
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		log.Print("Backfill: no missing market data in the last 90 days.")
		return nil
	}
	log.Printf("Backfill: %d rows have missing market data. Fetching series...", len(rows))

	updates := make([]Market, len(rows))
	var failed []string
	for _, f := range marketFields {
		var prices series
		fetched := false
		for i := range rows {
			if *f.value(&rows[i].Market) != nil {
				continue
			}
			if !fetched {
				fetched = true
				if prices = client.fetchSeries(ctx, f.symbol); len(prices) == 0 {
					failed = append(failed, f.name+"/"+f.symbol)
					break
				}
			}
			*f.value(&updates[i]) = prices.pickClose(rows[i].Date)
		}
	}

	updated := 0
	var errs []error
	for i, row := range rows {
		if updates[i] == (Market{}) {
			continue
		}
		if err := store.updateMarket(ctx, row.Date, updates[i]); err != nil {
			errs = append(errs, err)
			continue
		}
		updated++
	}
	log.Printf("Backfill complete: updated %d rows.", updated)
	if len(failed) > 0 {
		log.Printf("WARNING: backfill incomplete, failed to fetch: %s. Likely the Alpha Vantage quota "+
			"(free tier: 25 calls/day). The next daily run will retry the gaps.", strings.Join(failed, ", "))
	}
	return errors.Join(errs...)
}

func startOfDay(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }
