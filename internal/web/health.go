package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/settings"
)

// editionGrace is how long after a slot its edition may still be missing before health
// reports it. The scheduler checks every 30 s but waits up to 5 min for the first
// collection pass after a restart.
const editionGrace = 15 * time.Minute

// apiHealth serves GET /api/health to a bearer of the widget token: 200 "ok", or 503
// with one line per problem, so a monitor needs only the status code and its alert
// carries the reason.
func (s *Server) apiHealth(w http.ResponseWriter, r *http.Request) {
	if !s.Auth.ValidWidgetToken(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="newsfeed widget"`)
		http.Error(w, "invalid or missing widget token", http.StatusUnauthorized)
		return
	}
	problems, err := s.healthProblems(time.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if len(problems) > 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintln(w, strings.Join(problems, "\n"))
		return
	}
	fmt.Fprintln(w, "ok")
}

// healthProblems lists what needs attention: the database, an edition that should
// exist by now but doesn't, and enabled sources whose last fetch failed.
func (s *Server) healthProblems(now time.Time) ([]string, error) {
	if err := s.DB.Ping(); err != nil {
		return []string{"database: " + err.Error()}, nil
	}
	var out []string
	st := s.settings()
	if slots, err := settings.ParseSlots(st.Slots); err != nil {
		out = append(out, "edition times are invalid: "+err.Error())
	} else if at, ok := settings.MostRecent(slots, now, st.Location()); ok && now.Sub(at) > editionGrace {
		var n int
		if err := s.DB.QueryRow(`SELECT COUNT(*) FROM editions WHERE slot_key = ?`, settings.SlotKey(at)).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			out = append(out, fmt.Sprintf("edition %s was not built (%s overdue)",
				at.Format("Mon 15:04"), shortDur(now.Sub(at))))
		}
	}
	rows, err := s.DB.Query(`SELECT name, last_error FROM sources WHERE enabled = 1 AND last_error != '' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, msg string
		if err := rows.Scan(&name, &msg); err != nil {
			return nil, err
		}
		if r := []rune(msg); len(r) > 120 {
			msg = string(r[:120]) + "…"
		}
		out = append(out, fmt.Sprintf("source %s: %s", name, msg))
	}
	return out, rows.Err()
}

// shortDur formats d as "40m" or "3h05m".
func shortDur(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}
