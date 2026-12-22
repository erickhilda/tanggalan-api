package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"tanggalan-api/internal/database"
	"tanggalan-api/internal/scraper"
	"tanggalan-api/internal/server"

	_ "github.com/joho/godotenv/autoload"
)

func shutdownRuntime(runtime *server.Runtime) {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	for i, srv := range runtime.Servers {
		wg.Add(1)
		go func(role string, srv *http.Server) {
			defer wg.Done()
			if err := srv.Shutdown(shutdownCtx); err != nil {
				log.Printf("Server %s forced to shutdown with error: %v", role, err)
			}
		}(runtime.Roles[i], srv)
	}
	wg.Wait()

	if err := runtime.Store.Close(); err != nil {
		log.Printf("Failed to close database store: %v", err)
	}
	log.Println("Server exiting")
}

func main() {
	// Setup flags
	syncFlag := flag.Bool("sync", false, "Run the scraper to sync events instead of starting the web server")
	fileFlag := flag.String("file", "", "Path to the official SKB 3 Menteri PDF or text file. Required if -sync is true.")
	yearFlag := flag.Int("year", 0, "Year to sync. Required if -sync is true.")
	migrateFlag := flag.Bool("migrate", false, "Run pending database migrations and exit")
	flag.Parse()

	if *migrateFlag {
		store, backend, err := database.OpenStoreFromEnv(context.Background())
		if err != nil {
			log.Fatalf("Failed to run migrations: %v", err)
		}
		defer store.Close()
		log.Printf("Migrations complete on %s database backend", backend)
		return
	}

	// If -sync is true, we run the scraper and exit
	if *syncFlag {
		if *yearFlag == 0 {
			log.Fatal("The -year flag is required when using -sync. Example: go run cmd/api/main.go -sync -year 2024 -file \"...\"")
		}
		if *fileFlag == "" {
			log.Fatal("The -file flag is required when using -sync. Example: go run cmd/api/main.go -sync -year 2024 -file \"...\"")
		}

		store, backend, err := database.OpenStoreFromEnv(context.Background())
		if err != nil {
			log.Fatalf("Failed to open database: %v", err)
		}
		defer store.Close()
		log.Printf("Using %s database backend", backend)

		log.Printf("Starting full year sync for %d from file...", *yearFlag)
		status, err := scraper.SyncEventsFromFile(context.Background(), store, *fileFlag, *yearFlag)
		if err != nil {
			log.Fatalf("Failed to sync from file: %v", err)
		}
		log.Printf("Successfully synced year %d: %s", *yearFlag, status)

		log.Println("Sync process finished.")
		return // Exit early, do not start HTTP server
	}

	// Normal startup: Run all configured HTTP listeners
	runtime := server.NewHTTPServers()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, len(runtime.Servers))
	for i, srv := range runtime.Servers {
		role := runtime.Roles[i]
		log.Printf("Starting %s server on %s", role, srv.Addr)
		go func(role string, srv *http.Server) {
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				errCh <- fmt.Errorf("%s server: %w", role, err)
			}
		}(role, srv)
	}

	var serveErr error
	select {
	case <-ctx.Done():
		log.Println("shutting down gracefully, press Ctrl+C again to force")
	case serveErr = <-errCh:
		log.Printf("http server error: %v", serveErr)
	}

	shutdownRuntime(runtime)
	if serveErr != nil {
		log.Fatalf("http server error: %s", serveErr)
	}
	log.Println("Graceful shutdown complete.")
}
