package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"tanggalan-api/internal/database"
	"tanggalan-api/internal/scraper"
	"tanggalan-api/internal/server"

	_ "modernc.org/sqlite"
)

func gracefulShutdown(apiServer *http.Server, done chan bool) {
	// Create context that listens for the interrupt signal from the OS.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Listen for the interrupt signal.
	<-ctx.Done()

	log.Println("shutting down gracefully, press Ctrl+C again to force")

	// The context is used to inform the server it has 5 seconds to finish
	// the request it is currently handling
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := apiServer.Shutdown(ctx); err != nil {
		log.Printf("Server forced to shutdown with error: %v", err)
	}

	log.Println("Server exiting")

	// Notify the main goroutine that the shutdown is complete
	done <- true
}

func main() {
	// Setup flags
	syncFlag := flag.Bool("sync", false, "Run the scraper to sync events instead of starting the web server")
	monthFlag := flag.Int("month", 0, "Month to sync (1-12). Optional. If omitted, syncs the entire year.")
	yearFlag := flag.Int("year", 0, "Year to sync. Required if -sync is true.")
	flag.Parse()

	// If -sync is true, we run the scraper and exit
	if *syncFlag {
		if *yearFlag == 0 {
			log.Fatal("The -year flag is required when using -sync. Example: go run cmd/api/main.go -sync -year 2024")
		}

		var monthsToSync []int
		if *monthFlag == 0 {
			for i := 1; i <= 12; i++ {
				monthsToSync = append(monthsToSync, i)
			}
			log.Printf("Starting full year sync for %d...", *yearFlag)
		} else {
			monthsToSync = []int{*monthFlag}
		}

		dbPath := os.Getenv("DB_PATH")
		if dbPath == "" {
			dbPath = "data/database.sqlite" // Default fallback
		}

		conn, err := sql.Open("sqlite", dbPath)
		if err != nil {
			log.Fatalf("Failed to connect to database: %v", err)
		}
		defer conn.Close()

		queries := database.New(conn)

		for i, m := range monthsToSync {
			monthName, err := scraper.GetMonthName(m)
			if err != nil {
				log.Printf("Invalid month: %v", err)
				continue
			}

			log.Printf("Syncing %s %d...", monthName, *yearFlag)
			status, err := scraper.SyncEventsFromTanggalan(context.Background(), queries, monthName, *yearFlag)
			if err != nil {
				log.Printf("Failed to sync %s: %v", monthName, err)
			} else {
				log.Printf("Successfully synced %s: %s", monthName, status)
			}

			// Be nice to the server if syncing multiple months
			if len(monthsToSync) > 1 && i < len(monthsToSync)-1 {
				time.Sleep(500 * time.Millisecond)
			}
		}

		log.Println("Sync process finished.")
		return // Exit early, do not start HTTP server
	}

	// Normal startup: Run the web server
	apiServer := server.NewServer()

	// Create a done channel to signal when the shutdown is complete
	done := make(chan bool, 1)

	// Run graceful shutdown in a separate goroutine
	go gracefulShutdown(apiServer, done)

	log.Printf("Starting server on %s", apiServer.Addr)
	err := apiServer.ListenAndServe()
	if err != nil && err != http.ErrServerClosed {
		panic(fmt.Sprintf("http server error: %s", err))
	}

	// Wait for the graceful shutdown to complete
	<-done
	log.Println("Graceful shutdown complete.")
}