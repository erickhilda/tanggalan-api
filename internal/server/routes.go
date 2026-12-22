package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	db "tanggalan-api/internal/database"
	"tanggalan-api/internal/scraper"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

const maxUploadBytes = 20 << 20

func newRouter() *chi.Mux {
	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"https://*", "http://*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS", "PATCH"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
		AllowCredentials: true,
		MaxAge:           300,
	}))
	return r
}

// RegisterPublicRoutes mounts only the public calendar and read-only API.
// No /admin or /admin/api/* routes are registered.
func (s *Server) RegisterPublicRoutes() http.Handler {
	r := newRouter()

	r.Get("/", s.handlePublicCalendar)
	r.Get("/assets/depth.css", s.handleDepthCSS)
	r.Get("/api", s.handleGetEvents)
	r.Get("/api/years", s.handleGetAvailableYears)

	return r
}

// RegisterOperatorRoutes mounts the tailnet-only operator dashboard, the
// public surface, and the protected admin API.
func (s *Server) RegisterOperatorRoutes() http.Handler {
	r := newRouter()

	r.Get("/", s.handleAdminDashboard)
	r.Get("/admin", s.handleAdminDashboard)
	r.Get("/admin/", s.handleAdminDashboard)
	r.Get("/assets/depth.css", s.handleDepthCSS)
	r.Get("/api", s.handleGetEvents)
	r.Get("/api/years", s.handleGetAvailableYears)

	r.Post("/admin/api/login", s.handleLogin)
	r.Post("/admin/api/logout", s.handleLogout)

	r.Group(func(r chi.Router) {
		r.Use(s.requireAdmin)
		r.Get("/admin/api/me", s.handleMe)
		r.Post("/admin/api/parse", s.handleParse)
		r.Put("/admin/api/events/{year}", s.handlePublishYear)
	})

	return r
}

// RegisterRoutes mounts the combined public + operator router for local
// development on a single port and for existing tests.
func (s *Server) RegisterRoutes() http.Handler {
	r := newRouter()

	r.Get("/", s.handlePublicCalendar)
	r.Get("/admin", s.handleAdminDashboard)
	r.Get("/admin/", s.handleAdminDashboard)
	r.Get("/assets/depth.css", s.handleDepthCSS)

	r.Get("/api", s.handleGetEvents)
	r.Get("/api/years", s.handleGetAvailableYears)

	r.Post("/admin/api/login", s.handleLogin)
	r.Post("/admin/api/logout", s.handleLogout)

	r.Group(func(r chi.Router) {
		r.Use(s.requireAdmin)
		r.Get("/admin/api/me", s.handleMe)
		r.Post("/admin/api/parse", s.handleParse)
		r.Put("/admin/api/events/{year}", s.handlePublishYear)
	})

	return r
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// validYear reports whether value is a 4-digit year within 1900–2100.
func validYear(value string) (int, bool) {
	if len(value) != 4 {
		return 0, false
	}
	year, err := strconv.Atoi(value)
	if err != nil || year < 1900 || year > 2100 {
		return 0, false
	}
	return year, true
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.adminPassword == "" {
			http.Error(w, "admin access is not configured", http.StatusServiceUnavailable)
			return
		}
		if s.isAuthenticated(r) {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

func (s *Server) isAuthenticated(r *http.Request) bool {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && s.sessionValid(cookie.Value) {
		return true
	}
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		return s.passwordMatches(strings.TrimPrefix(authHeader, "Bearer "))
	}
	if _, password, ok := r.BasicAuth(); ok {
		return s.passwordMatches(password)
	}
	return false
}

func (s *Server) handleGetEvents(w http.ResponseWriter, r *http.Request) {
	yearParam := r.URL.Query().Get("year")
	if _, ok := validYear(yearParam); !ok {
		http.Error(w, "invalid or missing year", http.StatusBadRequest)
		return
	}

	monthParam := r.URL.Query().Get("month")
	var (
		events []db.Event
		err    error
	)
	if monthParam == "" {
		events, err = s.store.GetEventsByYear(r.Context(), yearParam)
	} else {
		month, convErr := strconv.Atoi(monthParam)
		if convErr != nil || month < 1 || month > 12 {
			http.Error(w, "invalid month", http.StatusBadRequest)
			return
		}
		events, err = s.store.GetEventsByMonthAndYear(r.Context(), yearParam, fmt.Sprintf("%02d", month))
	}
	if err != nil {
		http.Error(w, "failed to get events", http.StatusInternalServerError)
		return
	}
	if events == nil {
		events = []db.Event{}
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) handleGetAvailableYears(w http.ResponseWriter, r *http.Request) {
	years, err := s.store.GetAvailableYears(r.Context())
	if err != nil {
		http.Error(w, "failed to get years", http.StatusInternalServerError)
		return
	}
	if years == nil {
		years = []string{}
	}
	writeJSON(w, http.StatusOK, years)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.adminPassword == "" {
		http.Error(w, "admin access is not configured", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if !s.passwordMatches(body.Password) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	token, err := s.createSession()
	if err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.adminPassword == "" {
		http.Error(w, "admin access is not configured", http.StatusServiceUnavailable)
		return
	}
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		s.revokeSession(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

func (s *Server) handleParse(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid multipart form", http.StatusBadRequest)
		return
	}

	yearStr := r.FormValue("year")
	year, ok := validYear(yearStr)
	if !ok {
		http.Error(w, "invalid or missing year", http.StatusBadRequest)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	ext := strings.ToLower(filepath.Ext(header.Filename))
	if ext != ".pdf" && ext != ".txt" {
		http.Error(w, "file must be .pdf or .txt", http.StatusBadRequest)
		return
	}

	tmpFile, err := os.CreateTemp("", "tanggalan-upload-*"+ext)
	if err != nil {
		http.Error(w, "failed to store upload", http.StatusInternalServerError)
		return
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if _, err := io.Copy(tmpFile, file); err != nil {
		tmpFile.Close()
		http.Error(w, "failed to store upload", http.StatusInternalServerError)
		return
	}
	if err := tmpFile.Close(); err != nil {
		http.Error(w, "failed to store upload", http.StatusInternalServerError)
		return
	}

	events, err := scraper.ParseEventsFromFile(tmpPath, year)
	if err != nil {
		http.Error(w, "failed to parse file", http.StatusInternalServerError)
		return
	}
	if events == nil {
		events = []scraper.Holiday{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"year":   year,
		"events": events,
	})
}

func (s *Server) handlePublishYear(w http.ResponseWriter, r *http.Request) {
	yearParam := chi.URLParam(r, "year")
	year, ok := validYear(yearParam)
	if !ok {
		http.Error(w, "invalid year", http.StatusBadRequest)
		return
	}

	var body struct {
		Events []scraper.Holiday `json:"events"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxUploadBytes)).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	normalized := make([]scraper.Holiday, 0, len(body.Events))
	seen := make(map[string]struct{}, len(body.Events))
	for _, ev := range body.Events {
		title := strings.TrimSpace(ev.Title)
		if title == "" {
			http.Error(w, "event title is required", http.StatusBadRequest)
			return
		}
		date := strings.TrimSpace(ev.Date)
		parsed, err := time.Parse("2006-01-02", date)
		if err != nil || parsed.Format("2006-01-02") != date || parsed.Year() != year {
			http.Error(w, "invalid event date", http.StatusBadRequest)
			return
		}
		key := date + "\x00" + title
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, scraper.Holiday{
			Date:              date,
			Title:             title,
			IsNationalHoliday: ev.IsNationalHoliday,
		})
	}

	params := make([]db.InsertEventParams, 0, len(normalized))
	for _, ev := range normalized {
		params = append(params, db.InsertEventParams{
			Title:             ev.Title,
			Date:              ev.Date,
			IsNationalHoliday: ev.IsNationalHoliday,
		})
	}
	if err := s.store.ReplaceYearEvents(r.Context(), yearParam, params); err != nil {
		http.Error(w, "failed to replace events", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"year":      year,
		"published": len(normalized),
		"events":    normalized,
	})
}
