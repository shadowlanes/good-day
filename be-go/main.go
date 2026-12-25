package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/robfig/cron/v3"
)

func main() {
	_ = godotenv.Load() // optional, for local development

	geminiKey := os.Getenv("GEMINI_API_KEY")
	if geminiKey == "" {
		log.Fatal("CRITICAL ERROR: GEMINI_API_KEY must be set")
	}
	command := ""
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	if command != "" && command != "preview" && command != "rescore" {
		log.Fatalf("Unknown command %q; use preview, rescore, or none to start the server", command)
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "3001"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if command == "preview" { // before the database is opened: it must not need one
		if err := runPreview(ctx, newPulseService(nil, nil, geminiKey), os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}

	store, err := openStore(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("Database setup failed: %v", err)
	}
	defer store.pool.Close()

	market := newMarketClient(os.Getenv("ALPHA_VANTAGE_API_KEY"))
	service := newPulseService(store, market, geminiKey)
	if command == "rescore" {
		if err := runRescore(ctx, service, os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}

	server := &http.Server{
		Addr:              "0.0.0.0:" + port,
		Handler:           newHandler(store, service, os.Getenv("FRONTEND_URL"), port),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	backfill := func() {
		if err := backfillMarket(ctx, store, market); err != nil {
			log.Printf("Market backfill failed: %v", err)
		}
	}

	jobs := cron.New(cron.WithLocation(time.UTC))
	if _, err := jobs.AddFunc("50 23 * * *", func() {
		log.Print("Triggering scheduled Pulse-Check...")
		if _, err := service.runDailyCheck(ctx, time.Now()); err != nil {
			log.Printf("Scheduled Pulse-Check failed: %v", err)
		}
		// Repair market data gaps left by this or earlier runs (no API calls if none).
		backfill()
	}); err != nil {
		log.Fatal(err)
	}
	collect := func() {
		if err := service.collectNews(ctx); err != nil {
			log.Printf("News collection failed: %v", err)
		}
	}
	// The daily check collects once more itself.
	if _, err := jobs.AddFunc("50 5,11,17 * * *", collect); err != nil {
		log.Fatal(err)
	}
	jobs.Start()
	log.Print("Scheduled Pulse-Check job initialized (23:50 UTC daily)")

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

	log.Printf("Server running at http://%s", server.Addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-drained // ListenAndServe returns before in-flight requests finish
}
