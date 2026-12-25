package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/robfig/cron/v3"
)

func main() {
	logger := newLogger(os.Stdout)
	slog.SetDefault(logger)
	_ = godotenv.Load() // optional, for local development

	geminiKey := os.Getenv("GEMINI_API_KEY")
	if geminiKey == "" {
		fatal("GEMINI_API_KEY must be set")
	}
	command := ""
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	if command != "" && command != "preview" && command != "rescore" {
		fatal("Unknown command; use preview, rescore, or none to start the server", "command", command)
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "3001"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if command == "preview" { // before the database is opened: it must not need one
		if err := runPreview(ctx, newPulseService(nil, nil, geminiKey), os.Args[2:]); err != nil {
			fatal("Preview failed", "err", err)
		}
		return
	}

	store, err := openStore(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		fatal("Database setup failed", "err", err)
	}
	defer store.pool.Close()

	market := newMarketClient(os.Getenv("ALPHA_VANTAGE_API_KEY"))
	service := newPulseService(store, market, geminiKey)
	if command == "rescore" {
		if err := runRescore(ctx, service, os.Args[2:]); err != nil {
			fatal("Rescore failed", "err", err)
		}
		return
	}

	server := &http.Server{
		Addr:              "0.0.0.0:" + port,
		Handler:           newHandler(store, service, os.Getenv("FRONTEND_URL"), port),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError), // includes handler panics
	}

	backfill := func() {
		if err := backfillMarket(ctx, store, market); err != nil {
			logFailure("Market backfill failed", err)
		}
	}

	jobs := cron.New(cron.WithLocation(time.UTC))
	if _, err := jobs.AddFunc("50 23 * * *", func() {
		slog.Info("Triggering scheduled pulse check")
		if _, err := service.runDailyCheck(ctx, time.Now()); err != nil {
			logFailure("Scheduled pulse check failed", err)
		}
		// Repair market data gaps left by this or earlier runs (no API calls if none).
		backfill()
	}); err != nil {
		fatal("Scheduling the pulse check failed", "err", err)
	}
	collect := func() {
		if err := service.collectNews(ctx); err != nil {
			logFailure("News collection failed", err)
		}
	}
	// The daily check collects once more itself.
	if _, err := jobs.AddFunc("50 5,11,17 * * *", collect); err != nil {
		fatal("Scheduling news collection failed", "err", err)
	}
	jobs.Start()
	slog.Info("Scheduled pulse check initialized (23:50 UTC daily)")

	// In the background: a throttled Alpha Vantage must not delay serving.
	go backfill()
	go collect()

	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	slog.Info("Server running", "addr", server.Addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		fatal("Server failed", "err", err)
	}
	<-drained // ListenAndServe returns before in-flight requests finish
}
