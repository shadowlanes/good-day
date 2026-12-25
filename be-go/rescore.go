package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"os"
	"slices"
	"time"
)

const maxPreviewDays = 30

// ratePastDays rates days from Wikipedia and passes each one to save as soon as it is done,
// so an interrupted run loses nothing. It makes one Gemini request per day, like the daily
// check: with several days in a request, the model picks too few stories.
func (s *PulseService) ratePastDays(ctx context.Context, days []time.Time, save func(time.Time, DayRating) error) error {
	for page := range slices.Chunk(days, 50) {
		events, err := fetchWikipedia(ctx, s.wikipediaURL, page)
		if err != nil {
			return err
		}
		for _, day := range page {
			name := day.Format(time.DateOnly)
			if len(events[day]) == 0 {
				return fmt.Errorf("no news found for %s", name)
			}
			rating, err := s.rateDay(ctx, events[day])
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if err := save(day, rating); err != nil {
				return err
			}
			slog.Info("Rated day", "date", name)
			// The free tier allows 15 requests per minute.
			if err := sleep(ctx, 2*s.geminiRetryDelay); err != nil {
				return err
			}
		}
	}
	return nil
}

func measureBaseline(raw []float64) (Baseline, error) {
	if len(raw) < 2 {
		return Baseline{}, errors.New("not enough days to measure a baseline")
	}
	var sum, squares float64
	for _, v := range raw {
		sum += v
	}
	mean := sum / float64(len(raw))
	for _, v := range raw {
		squares += (v - mean) * (v - mean)
	}
	b := Baseline{mean, math.Sqrt(squares / float64(len(raw)))}
	if !(b.SD > 0) {
		return Baseline{}, errors.New("the days do not vary")
	}
	return b, nil
}

// runPreview rates the last days into a file and never touches a database. Days already
// in the file are not rated again.
func runPreview(ctx context.Context, service *PulseService, args []string) error {
	flags := flag.NewFlagSet("preview", flag.ExitOnError)
	count := flags.Int("days", maxPreviewDays, "number of days before today")
	out := flags.String("out", "preview.json", "result file")
	_ = flags.Parse(args)
	if *count < 1 || *count > maxPreviewDays {
		return fmt.Errorf("-days must be 1 to %d", maxPreviewDays)
	}

	ratings := map[string]DayRating{}
	if data, err := os.ReadFile(*out); err == nil {
		if err := json.Unmarshal(data, &ratings); err != nil {
			return fmt.Errorf("%s: %w", *out, err)
		}
	}
	var days []time.Time
	for i := *count; i >= 1; i-- {
		day := startOfDay(time.Now()).AddDate(0, 0, -i)
		if _, done := ratings[day.Format(time.DateOnly)]; !done {
			days = append(days, day)
		}
	}
	err := service.ratePastDays(ctx, days, func(day time.Time, r DayRating) error {
		ratings[day.Format(time.DateOnly)] = r
		data, err := json.MarshalIndent(ratings, "", " ")
		if err != nil {
			return err
		}
		return os.WriteFile(*out, data, 0o644)
	})
	if err != nil {
		return err
	}
	var raw []float64
	for _, r := range ratings {
		raw = append(raw, r.raw())
	}
	baseline, err := measureBaseline(raw)
	if err != nil {
		return err
	}
	slog.Info("Preview complete", "days", len(raw), "mean", baseline.Mean, "sd", baseline.SD)
	return nil
}

// runRescore rates the stored days that have no rating yet, without changing what the site
// shows. With -apply it then measures the baseline and switches every day over at once.
func runRescore(ctx context.Context, service *PulseService, args []string) error {
	flags := flag.NewFlagSet("rescore", flag.ExitOnError)
	maxDays := flags.Int("max-days", 400, "stop after this many days (one Gemini request each), to leave quota for the daily check")
	apply := flags.Bool("apply", false, "switch the site to the new scores")
	_ = flags.Parse(args)

	store := service.store
	days, err := store.unratedDays(ctx)
	if err != nil {
		return err
	}
	if *apply {
		if len(days) > 0 {
			return fmt.Errorf("%d days are not rated yet; run rescore without -apply first", len(days))
		}
		baseline, n, err := store.applyRatings(ctx)
		if err != nil {
			return err
		}
		slog.Info("Rescore applied", "days", n, "mean", baseline.Mean, "sd", baseline.SD)
		return nil
	}

	todo := days[:min(len(days), max(0, *maxDays))]
	slog.Info("Rating days", "unrated", len(days), "thisRun", len(todo))
	if err := service.ratePastDays(ctx, todo, func(day time.Time, r DayRating) error {
		return store.stageRating(ctx, day, r)
	}); err != nil {
		return fmt.Errorf("%w (finished days are saved; run again to continue)", err)
	}
	slog.Info("Rating run complete", "daysLeft", len(days)-len(todo))
	return nil
}
