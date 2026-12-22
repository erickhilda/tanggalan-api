package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	db "tanggalan-api/internal/database"

	_ "github.com/joho/godotenv/autoload"
)

const (
	sessionCookieName = "tanggalan_admin_session"
	sessionTTL        = 24 * time.Hour
)

type Server struct {
	port          int
	store         db.EventStore
	adminPassword string
	sessionsMu    sync.Mutex
	sessions      map[string]time.Time
}

func NewServerWithStore(store db.EventStore, adminPassword string) *Server {
	return &Server{
		store:         store,
		adminPassword: adminPassword,
		sessions:      make(map[string]time.Time),
	}
}

func NewServerWithDB(dbConn *sql.DB, adminPassword string) *Server {
	return NewServerWithStore(db.NewSQLiteStore(dbConn), adminPassword)
}

func NewServer() *http.Server {
	port, err := strconv.Atoi(os.Getenv("PORT"))
	if err != nil || port == 0 {
		port = 8080
	}

	// 1. Setup database backend (SakuDB or local SQLite)
	store, backend, err := db.OpenStoreFromEnv(context.Background())
	if err != nil {
		panic(err)
	}
	log.Printf("database backend: %s", backend)

	// 2. Setup server
	s := NewServerWithStore(store, os.Getenv("ADMIN_PASSWORD"))
	s.port = port

	// Declare Server config
	server := &http.Server{
		Addr:         fmt.Sprintf(":%d", s.port),
		Handler:      s.RegisterRoutes(),
		IdleTimeout:  time.Minute,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 30 * time.Second,
	}

	return server
}

func (s *Server) newSessionToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func (s *Server) createSession() (string, error) {
	token, err := s.newSessionToken()
	if err != nil {
		return "", err
	}
	s.sessionsMu.Lock()
	s.sessions[token] = time.Now().Add(sessionTTL)
	s.sessionsMu.Unlock()
	return token, nil
}

func (s *Server) sessionValid(token string) bool {
	if token == "" {
		return false
	}
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	expiry, ok := s.sessions[token]
	if !ok {
		return false
	}
	if time.Now().After(expiry) {
		delete(s.sessions, token)
		return false
	}
	return true
}

func (s *Server) revokeSession(token string) {
	if token == "" {
		return
	}
	s.sessionsMu.Lock()
	delete(s.sessions, token)
	s.sessionsMu.Unlock()
}

func (s *Server) passwordMatches(candidate string) bool {
	if s.adminPassword == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(s.adminPassword)) == 1
}
