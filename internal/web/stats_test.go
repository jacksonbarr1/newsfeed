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
)

func TestSourceStats(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	ago := func(h int) int64 { return now.Add(-time.Duration(h) * time.Hour).Unix() }
	exec(`INSERT INTO sources(id, name, kind, created_at, max_per_edition) VALUES (1, 'HN', 'hn', 0, 8), (2, 'Blog', 'rss', 0, 0)`)

	// 4 editions over the last 2 days (first one 48 h ago -> 2.0 days covered).
	// HN: 10 offered per edition, 2 shown in each -> 40 offered, 8 shown, 32 cut; 4 opened, 2 marked read.
	// Blog: one shown item in the newest edition, opened.
	for e, h := range []int{48, 36, 24, 12} {
		for i := 0; i < 10; i++ {
			status := "cut"
			if i < 2 {
				status = "shown"
			}
			opened := status == "shown" && e < 2               // editions 0 and 1: 4 opened
			dismissed := status == "shown" && e == 2 && i == 0 // 1 marked read
			if status == "shown" && e == 3 && i == 0 {
				dismissed = true // 2nd marked read
			}
			exec(`INSERT INTO facts(source_id, source_name, edition_at, status, rank_score, opened, dismissed) VALUES (1, 'HN', ?, ?, 0, ?, ?)`,
				ago(h), status, opened, dismissed)
		}
	}
	exec(`INSERT INTO facts(source_id, source_name, edition_at, status, rank_score, opened) VALUES (2, 'Blog', ?, 'shown', 0, 1)`, ago(12))
	// A fact older than 7 days only counts in the 30-day window.
	exec(`INSERT INTO facts(source_id, source_name, edition_at, status, rank_score) VALUES (2, 'Blog', ?, 'shown', 0)`, ago(10*24))
	// Items: HN fetched 30 in the last 3 days (5 dupes); an item 9 days old is outside the 7-day fetch window.
	for i := 0; i < 30; i++ {
		var dup any
		if i < 5 {
			dup = 1
		}
		exec(`INSERT INTO items(source_id, external_id, canonical_url, url, title, published_at, first_seen_at, dup_of)
			VALUES (1, ?, '', '', 't', 0, ?, ?)`, i, ago(72), dup)
	}
	exec(`INSERT INTO items(source_id, external_id, canonical_url, url, title, published_at, first_seen_at) VALUES (2, 'old', '', '', 't', 0, ?)`, ago(9*24))

	list, err := sourceStats(d, now, 7)
	if err != nil {
		t.Fatal(err)
	}
	hn, blog := list[0], list[1]
	if hn.Source.Name != "HN" {
		hn, blog = blog, hn
	}
	if hn.Offered != 40 || hn.Shown != 8 || hn.Cut != 32 || hn.Opened != 4 || hn.Dismissed != 2 || hn.Ignored() != 2 {
		t.Fatalf("HN tally %+v", hn.Tally)
	}
	if hn.Editions != 4 || hn.Days < 1.99 || hn.Days > 2.01 {
		t.Fatalf("coverage: %d editions, %.2f days", hn.Editions, hn.Days)
	}
	if hn.OfferedPerDay() != 20 || hn.ShownPerEdition() != 2 || hn.CutPct() != 80 || hn.OpenPct() != 50 || hn.DismissPct() != 25 {
		t.Fatalf("HN rates: %v/day, %v/ed, cut %d%%, open %d%%, dismiss %d%%",
			hn.OfferedPerDay(), hn.ShownPerEdition(), hn.CutPct(), hn.OpenPct(), hn.DismissPct())
	}
	if hn.Fetched7 != 30 || hn.Dupes7 != 5 || hn.FetchedPerDay() < 9.99 || hn.FetchedPerDay() > 10.01 {
		t.Fatalf("HN fetched %d (dupes %d), %.2f/day", hn.Fetched7, hn.Dupes7, hn.FetchedPerDay())
	}
	if blog.Shown != 1 || blog.Fetched7 != 0 || blog.CutPct() != 0 || blog.OpenPct() != 100 {
		t.Fatalf("Blog %+v fetched %d", blog.Tally, blog.Fetched7)
	}
	if l30, _ := sourceStats(d, now, 30); l30[0].Editions != 5 {
		t.Fatalf("30-day window: %d editions, want 5", l30[0].Editions)
	}

	days, err := sourceDays(d, 1, now, time.UTC, 14)
	if err != nil {
		t.Fatal(err)
	}
	var sum Tally
	for _, r := range days {
		sum.Offered += r.Offered
		sum.Shown += r.Shown
		sum.Opened += r.Opened
	}
	if len(days) != 14 || sum.Offered != 40 || sum.Shown != 8 || sum.Opened != 4 {
		t.Fatalf("daily: %d rows, sum %+v", len(days), sum)
	}
	if Pct(1, 0) != -1 || pctText(-1) != "–" || pctText(50) != "50%" {
		t.Fatal("pct helpers")
	}
	if w := windowsFor(90); len(w) != 3 || w[2] != 90 {
		t.Fatalf("windowsFor(90) = %v", w)
	}
	if w := windowsFor(10); len(w) != 2 || w[1] != 10 {
		t.Fatalf("windowsFor(10) = %v", w)
	}

	// Both pages render.
	a, err := auth.New(d, "https://newsfeed.example")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(d, a, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	h, cookie := s.Handler(), loginCookie(t, a)
	for path, want := range map[string]string{
		"/admin/stats?days=7":           "20.0", // HN offered/day (the default 30-day window covers 10 days: 4.0)
		"/admin/stats?days=90&sort=cut": "<strong>90 days</strong>",
		"/admin/sources/1/stats":        "source max reached",
		"/admin/sources/2/stats":        "Last 14 days",
	} {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("GET %s: %d, want %q in body", path, w.Code, want)
		}
	}
	r := httptest.NewRequest("GET", "/admin/sources/99/stats", nil)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Errorf("unknown source: %d", w.Code)
	}
}
