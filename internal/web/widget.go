package web

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/edition"
)

// widgetStats is the JSON for dashboard widgets (e.g. Homepage customapi).
// Counts only: no titles or links, so the dashboard never becomes a second place to read.
type widgetStats struct {
	Unread         int    `json:"unread"`          // latest edition: shown items neither opened nor dismissed
	Total          int    `json:"total"`           // latest edition: shown items
	Edition        string `json:"edition"`         // latest edition, e.g. "Sat 08:00"; "" before the first
	Backlog        int    `json:"backlog"`         // unread in older retained editions
	SourcesFailing int    `json:"sources_failing"` // enabled sources whose last fetch failed
}

// apiWidget serves GET /api/widget to a bearer of the widget token (no session).
func (s *Server) apiWidget(w http.ResponseWriter, r *http.Request) {
	if !s.Auth.ValidWidgetToken(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="newsfeed widget"`)
		http.Error(w, "invalid or missing widget token", http.StatusUnauthorized)
		return
	}
	st := s.settings()
	all, err := edition.List(s.DB, st.Location())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var out widgetStats
	for i, e := range all { // newest first
		if i == 0 {
			out.Unread, out.Total, out.Edition = e.Unread, e.Total, e.ScheduledAt.Format("Mon 15:04")
			continue
		}
		out.Backlog += e.Unread
	}
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM sources WHERE `+failingWhere, time.Now().Add(-failingGrace).Unix()).Scan(&out.SourcesFailing); err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (s *Server) adminNewWidgetToken(w http.ResponseWriter, r *http.Request) {
	tok, err := s.Auth.NewWidgetToken()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.securityPageWith(w, r, securityData{NewWidgetToken: tok}, "")
}

func (s *Server) adminRevokeWidgetToken(w http.ResponseWriter, r *http.Request) {
	if err := s.Auth.RevokeWidgetToken(); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/security?ok=widget-revoked", http.StatusSeeOther)
}
