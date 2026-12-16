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

	newsKey, geminiKey, gnewsKey := os.Getenv("NEWS_API_KEY"), os.Getenv("GEMINI_API_KEY"), os.Getenv("GNEWS_API_KEY")
	if newsKey == "" || geminiKey == "" || gnewsKey == "" {
		log.Fatal("CRITICAL ERROR: NEWS_API_KEY, GEMINI_API_KEY, and GNEWS_API_KEY must be set")
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "3001"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := openStore(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("Database setup failed: %v", err)
	}
	defer store.pool.Close()

	market := newMarketClient(os.Getenv("ALPHA_VANTAGE_API_KEY"))
	service := newPulseService(store, market, newsKey, gnewsKey, geminiKey)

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
	jobs.Start()
	log.Print("Scheduled Pulse-Check job initialized (23:50 UTC daily)")

	// In the background: a throttled Alpha Vantage must not delay serving.
	go backfill()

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
