package server

import (
	_ "embed"
	"net/http"
)

//go:embed web/index.html
var publicCalendarHTML []byte

//go:embed web/admin.html
var adminDashboardHTML []byte

//go:embed web/depth.css
var depthCSS []byte

func (s *Server) handlePublicCalendar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write(publicCalendarHTML)
}

func (s *Server) handleAdminDashboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	w.Write(adminDashboardHTML)
}

func (s *Server) handleDepthCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	w.Write(depthCSS)
}
