package web

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
	"github.com/jacksonbarr1/newsfeed/internal/db"
	"github.com/jacksonbarr1/newsfeed/internal/settings"
)

func TestAPIHealth(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	a, err := auth.New(d, "https://newsfeed.example")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(d, a, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	h := s.Handler()
	get := func(tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/health", nil)
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := get(""); w.Code != 401 {
		t.Fatalf("no token: %d", w.Code)
	}
	tok, err := a.NewWidgetToken()
	if err != nil {
		t.Fatal(err)
	}

	// Slot logic with a fixed clock: default slots 08:00 and 16:00 America/New_York.
	st := s.settings()
	slots, err := settings.ParseSlots(st.Slots)
	if err != nil {
		t.Fatal(err)
	}
	loc := st.Location()
	slot := time.Date(2026, 12, 14, 8, 0, 0, 0, loc) // a Monday
	if at, _ := settings.MostRecent(slots, slot.Add(time.Hour), loc); !at.Equal(slot) {
		t.Fatalf("test assumes default slots include 08:00 daily, got %v", at)
	}
	check := func(now time.Time, want ...string) {
		t.Helper()
		got, err := s.healthProblems(now)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("at %s: got %q, want %q", now.Format("15:04"), got, want)
		}
	}
	check(slot.Add(10 * time.Minute))                                                // within grace
	check(slot.Add(40*time.Minute), "edition Mon 08:00 was not built (40m overdue)") // missing
	exec(`INSERT INTO editions(slot_key, scheduled_at, built_at) VALUES (?, ?, ?)`, settings.SlotKey(slot), slot.Unix(), slot.Unix())
	check(slot.Add(40 * time.Minute)) // built

	exec(`INSERT INTO sources(id, name, kind, created_at, last_error) VALUES (1, 'Lobsters', 'rss', 0, 'timeout'), (2, 'b', 'rss', 0, '')`)
	exec(`INSERT INTO sources(id, name, kind, created_at, last_error, enabled) VALUES (3, 'off', 'rss', 0, 'boom', 0)`)
	check(slot.Add(40*time.Minute), "source Lobsters: The site took too long to respond.")

	// A one-off error on a source that worked an hour ago, and a source added an hour
	// ago that never worked: both stay quiet until 12 h without a successful fetch.
	t0 := slot.Add(40 * time.Minute)
	exec(`INSERT INTO sources(id, name, kind, created_at, last_error, last_ok_at) VALUES (4, 'Blip', 'rss', 0, 'lookup x: server misbehaving', ?)`, t0.Add(-time.Hour).Unix())
	exec(`INSERT INTO sources(id, name, kind, created_at, last_error) VALUES (5, 'Fresh', 'rss', ?, 'HTTP 404 from x')`, t0.Add(-time.Hour).Unix())
	check(t0, "source Lobsters: The site took too long to respond.")
	exec(`UPDATE sources SET last_ok_at = ? WHERE id = 4`, t0.Add(-11*time.Hour).Unix())
	exec(`UPDATE sources SET created_at = ? WHERE id = 5`, t0.Add(-11*time.Hour).Unix())
	check(t0, "source Lobsters: The site took too long to respond.") // 11 h: still quiet
	exec(`UPDATE sources SET last_ok_at = ? WHERE id = 4`, t0.Add(-13*time.Hour).Unix())
	exec(`UPDATE sources SET created_at = ? WHERE id = 5`, t0.Add(-13*time.Hour).Unix())
	check(t0, // 13 h without success: now reported
		"source Blip: Couldn't look up the site's address (temporary DNS problem).",
		"source Fresh: Feed not found: it may have moved or been removed.",
		"source Lobsters: The site took too long to respond.")
	exec(`DELETE FROM sources WHERE id IN (4, 5)`)

	check(slot.Add(17*time.Hour+5*time.Minute), // next day 01:05: 16:00 slot missing
		"edition Mon 16:00 was not built (9h05m overdue)", "source Lobsters: The site took too long to respond.")

	// Over HTTP (real clock): give the current slot an edition, then 503 with the reason / 200 ok.
	if at, ok := settings.MostRecent(slots, time.Now(), loc); ok {
		exec(`INSERT OR IGNORE INTO editions(slot_key, scheduled_at, built_at) VALUES (?, ?, ?)`, settings.SlotKey(at), at.Unix(), at.Unix())
	}
	if w := get(tok); w.Code != 503 || w.Body.String() != "source Lobsters: The site took too long to respond.\n" {
		t.Fatalf("failing: %d %q", w.Code, w.Body)
	}
	exec(`UPDATE sources SET last_error = ''`)
	if w := get(tok); w.Code != 200 || w.Body.String() != "ok\n" {
		t.Fatalf("healthy: %d %q", w.Code, w.Body)
	}
}

func TestShortDur(t *testing.T) {
	for d, want := range map[time.Duration]string{40 * time.Minute: "40m", 3*time.Hour + 5*time.Minute: "3h05m", 0: "0m"} {
		if got := shortDur(d); got != want {
			t.Errorf("shortDur(%v) = %q, want %q", d, got, want)
		}
	}
}
