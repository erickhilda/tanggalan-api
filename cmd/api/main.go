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

	_ "github.com/joho/godotenv/autoload"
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
	fileFlag := flag.String("file", "", "Path to the official SKB 3 Menteri PDF or text file. Required if -sync is true.")
	yearFlag := flag.Int("year", 0, "Year to sync. Required if -sync is true.")
	flag.Parse()

	// If -sync is true, we run the scraper and exit
	if *syncFlag {
		if *yearFlag == 0 {
			log.Fatal("The -year flag is required when using -sync. Example: go run cmd/api/main.go -sync -year 2024 -file \"...\"")
		}
		if *fileFlag == "" {
			log.Fatal("The -file flag is required when using -sync. Example: go run cmd/api/main.go -sync -year 2024 -file \"...\"")
		}

		dbPath := os.Getenv("DB_PATH")
		if dbPath == "" {
			dbPath = "./data/dev.db" // Default fallback
		}

		conn, err := sql.Open("sqlite", dbPath)
		if err != nil {
			log.Fatalf("Failed to connect to database: %v", err)
		}
		defer conn.Close()

		queries := database.New(conn)

		log.Printf("Starting full year sync for %d from file...", *yearFlag)
		status, err := scraper.SyncEventsFromFile(context.Background(), queries, *fileFlag, *yearFlag)
		if err != nil {
			log.Fatalf("Failed to sync from file: %v", err)
		}
		log.Printf("Successfully synced year %d: %s", *yearFlag, status)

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
