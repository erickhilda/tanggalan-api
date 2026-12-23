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
	"strings"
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

// Runtime owns the HTTP listeners and database store for one process.
type Runtime struct {
	Servers []*http.Server
	Roles   []string
	Store   db.EventStore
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

func parsePort(raw string) (int, bool) {
	port, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:         addr,
		Handler:      handler,
		IdleTimeout:  time.Minute,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 60 * time.Second,
	}
}

// NewHTTPServers opens the configured store and builds the HTTP listeners.
// With OPERATOR_PORT set to a valid port distinct from PORT, the primary
// listener serves only public routes and a second listener serves the operator
// surface. Otherwise a single combined listener is returned.
func NewHTTPServers() *Runtime {
	port, ok := parsePort(os.Getenv("PORT"))
	if !ok {
		port = 8080
	}

	store, backend, err := db.OpenStoreFromEnv(context.Background())
	if err != nil {
		panic(err)
	}
	log.Printf("database backend: %s", backend)

	s := NewServerWithStore(store, os.Getenv("ADMIN_PASSWORD"))
	s.port = port

	operatorRaw := strings.TrimSpace(os.Getenv("OPERATOR_PORT"))
	operatorPort, operatorValid := parsePort(operatorRaw)
	if operatorRaw != "" && (!operatorValid || operatorPort == port) {
		log.Printf("OPERATOR_PORT=%q is invalid or equals PORT=%d; using combined listener", operatorRaw, port)
		operatorValid = false
	}

	if !operatorValid {
		return &Runtime{
			Servers: []*http.Server{newHTTPServer(fmt.Sprintf(":%d", port), s.RegisterRoutes())},
			Roles:   []string{"combined"},
			Store:   store,
		}
	}

	return &Runtime{
		Servers: []*http.Server{
			newHTTPServer(fmt.Sprintf(":%d", port), s.RegisterPublicRoutes()),
			newHTTPServer(fmt.Sprintf(":%d", operatorPort), s.RegisterOperatorRoutes()),
		},
		Roles: []string{"public", "operator"},
		Store: store,
	}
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
