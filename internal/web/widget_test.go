package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
	"github.com/jacksonbarr1/newsfeed/internal/db"
)

func TestAPIWidget(t *testing.T) {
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
	h := s.Handler()
	get := func(tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/widget", nil)
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	if w := get(""); w.Code != 401 {
		t.Fatalf("no token, no widget token configured: got %d", w.Code)
	}
	tok, err := a.NewWidgetToken()
	if err != nil {
		t.Fatal(err)
	}
	if w := get("nfw_wrong"); w.Code != 401 {
		t.Fatalf("wrong token: got %d", w.Code)
	}
	w := get(tok)
	if w.Code != 200 {
		t.Fatalf("empty db: got %d %s", w.Code, w.Body)
	}
	if got := w.Body.String(); got != `{"unread":0,"total":0,"edition":"","backlog":0,"sources_failing":0}`+"\n" {
		t.Fatalf("empty db body: %s", got)
	}

	// Two sources (one failing, one failing but disabled), two editions.
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO sources(id, name, kind, created_at, last_error) VALUES (1, 'a', 'rss', 0, 'boom'), (2, 'b', 'rss', 0, '')`)
	exec(`INSERT INTO sources(id, name, kind, created_at, last_error, enabled) VALUES (3, 'c', 'rss', 0, 'boom', 0)`)
	// Worked 10 minutes ago: a fresh error does not count as failing yet (12 h grace).
	exec(`INSERT INTO sources(id, name, kind, created_at, last_error, last_ok_at) VALUES (4, 'd', 'rss', 0, 'boom', strftime('%s','now') - 600)`)
	for i := 1; i <= 6; i++ {
		exec(`INSERT INTO items(id, source_id, external_id, canonical_url, url, title, published_at, first_seen_at) VALUES (?, 1, ?, '', '', 't', 0, 0)`, i, i)
	}
	exec(`INSERT INTO editions(id, slot_key, scheduled_at, built_at) VALUES (1, 'old', 1000, 1000), (2, 'new', 1765699200, 2000)`)
	// old edition: items 1,2 shown (1 opened) -> backlog 1
	// new edition: items 3,4,5 shown, 6 cut; 4 dismissed -> unread 2 of 3
	exec(`INSERT INTO edition_items(edition_id, item_id, status, position, rank_score) VALUES
		(1,1,'shown',1,0),(1,2,'shown',2,0),(2,3,'shown',1,0),(2,4,'shown',2,0),(2,5,'shown',3,0),(2,6,'cut',4,0)`)
	exec(`UPDATE items SET opened_at = 1 WHERE id = 1`)
	exec(`UPDATE items SET dismissed_at = 1 WHERE id = 4`)

	w = get(tok)
	var got widgetStats
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err, w.Body)
	}
	want := widgetStats{Unread: 2, Total: 3, Edition: got.Edition, Backlog: 1, SourcesFailing: 1}
	if got != want || got.Edition == "" {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if a.WidgetTokenInfo().LastUsedAt.Valid == false {
		t.Fatal("last_used_at not recorded")
	}

	// Rotating invalidates the old token; revoking invalidates everything.
	tok2, _ := a.NewWidgetToken()
	if w := get(tok); w.Code != 401 {
		t.Fatalf("old token after rotate: got %d", w.Code)
	}
	if w := get(tok2); w.Code != 200 {
		t.Fatalf("new token: got %d", w.Code)
	}
	a.RevokeWidgetToken()
	if w := get(tok2); w.Code != http.StatusUnauthorized {
		t.Fatalf("after revoke: got %d", w.Code)
	}
	// The token must not unlock session-only pages.
	r := httptest.NewRequest("GET", "/admin/security", nil)
	r.Header.Set("Authorization", "Bearer "+tok2)
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, r)
	if rw.Code != http.StatusSeeOther {
		t.Fatalf("token on admin page: got %d, want redirect to login", rw.Code)
	}
}
