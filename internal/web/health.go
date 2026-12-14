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

// failingGrace is how long a source must have gone without a successful fetch (or,
// if it never had one, since it was added) before /api/health and the widget count
// it as failing. One-off errors (a DNS hiccup, a 503) clear on the next fetch or a
// retry long before that; the sources list still shows every error at once.
const failingGrace = 12 * time.Hour

// failingWhere selects enabled sources that have been failing for failingGrace;
// its one argument is the cut-off time (unix seconds).
const failingWhere = `enabled = 1 AND last_error != '' AND COALESCE(last_ok_at, created_at) < ?`

// healthProblems lists what needs attention: the database, an edition that should
// exist by now but doesn't, and enabled sources failing for over failingGrace.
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
	rows, err := s.DB.Query(`SELECT name, last_error FROM sources WHERE `+failingWhere+` ORDER BY name`, now.Add(-failingGrace).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, msg string
		if err := rows.Scan(&name, &msg); err != nil {
			return nil, err
		}
		out = append(out, fmt.Sprintf("source %s: %s", name, friendlyError(msg)))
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
