package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
	"github.com/jacksonbarr1/newsfeed/internal/db"
	"github.com/jacksonbarr1/newsfeed/internal/edition"
)

// Mark read / mark unread from the item menu: state in items and facts, and the routes.
func TestMarkReadUnread(t *testing.T) {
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
	exec(`INSERT INTO sources (id, name, kind, url, created_at) VALUES (1, 's', 'rss', 'https://example.com/feed', 0)`)
	for _, id := range []int{1, 2} {
		exec(`INSERT INTO items (id, source_id, external_id, canonical_url, url, title, published_at, first_seen_at)
			VALUES (?, 1, ?, ?, ?, 't', 0, 0)`, id, id, "https://example.com/"+string(rune('0'+id)), "https://example.com/")
		exec(`INSERT INTO facts (item_id, source_id, source_name, edition_at, status, rank_score) VALUES (?, 1, 's', 0, 'shown', 0)`, id)
	}
	state := func(id int) (opened, dismissed bool, fOpened, fDismissed int) {
		t.Helper()
		if err := d.QueryRow(`SELECT i.opened_at IS NOT NULL, i.dismissed_at IS NOT NULL, f.opened, f.dismissed
			FROM items i JOIN facts f ON f.item_id = i.id WHERE i.id = ?`, id).Scan(&opened, &dismissed, &fOpened, &fDismissed); err != nil {
			t.Fatal(err)
		}
		return
	}

	// Item 1: mark read without opening = dismissed; then unread clears it.
	if err := edition.SetRead(d, 1, true); err != nil {
		t.Fatal(err)
	}
	if o, x, fo, fx := state(1); o || !x || fo != 0 || fx != 1 {
		t.Fatalf("after read: opened=%v dismissed=%v facts=%d/%d", o, x, fo, fx)
	}
	// Item 2: opened, then "mark read" changes nothing; "mark unread" clears opened but facts keep the open.
	if _, err := edition.Open(d, 2, false); err != nil {
		t.Fatal(err)
	}
	if err := edition.SetRead(d, 2, true); err != nil {
		t.Fatal(err)
	}
	if o, x, fo, fx := state(2); !o || x || fo != 1 || fx != 0 {
		t.Fatalf("opened then read: opened=%v dismissed=%v facts=%d/%d", o, x, fo, fx)
	}

	// Routes (owner session) for the unread direction, with fetch and with a plain form post.
	a, err := auth.New(d, "https://newsfeed.example")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(d, a, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, a)
	h := s.Handler()
	post := func(path string, fetch bool) int {
		r := httptest.NewRequest("POST", path, strings.NewReader("back=/e/1"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "https://newsfeed.example")
		r.AddCookie(cookie)
		if fetch {
			r.Header.Set("X-Requested-With", "fetch")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := post("/items/1/unread", true); c != 204 {
		t.Fatalf("fetch unread: %d", c)
	}
	if o, x, _, fx := state(1); o || x || fx != 0 {
		t.Fatalf("item 1 after unread: opened=%v dismissed=%v facts.dismissed=%d", o, x, fx)
	}
	if c := post("/items/2/unread", false); c != 303 {
		t.Fatalf("form unread: %d", c)
	}
	if o, x, fo, _ := state(2); o || x || fo != 1 {
		t.Fatalf("item 2 after unread: opened=%v dismissed=%v facts.opened=%d (history must stay)", o, x, fo)
	}
	if c := post("/items/1/read", true); c != 204 {
		t.Fatalf("fetch read: %d", c)
	}
	if _, x, _, _ := state(1); !x {
		t.Fatal("item 1 should be read again")
	}
	if c := post("/items/1/dismiss", true); c != 404 && c != 405 {
		t.Fatalf("old /dismiss route should be gone, got %d", c)
	}

	// The edition page renders the ⋯ menu with the label matching each item's state.
	exec(`INSERT INTO editions (id, slot_key, scheduled_at, built_at) VALUES (1, 'k', 0, 0)`)
	exec(`INSERT INTO edition_items (edition_id, item_id, status, position, rank_score) VALUES (1, 1, 'shown', 0, 0), (1, 2, 'shown', 1, 0)`)
	r := httptest.NewRequest("GET", "/e/1", nil)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	if w.Code != 200 {
		t.Fatalf("GET /e/1: %d %s", w.Code, body)
	}
	for _, want := range []string{
		`action="/items/1/unread" data-toggle-read`, ">Mark unread</button>", // item 1 is read
		`action="/items/2/read" data-toggle-read`, ">Mark read</button>", // item 2 was marked unread
		`<details class="menu">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("edition page lacks %q", want)
		}
	}
}

// loginCookie creates an owner session the way a passkey login would and returns its cookie.
func loginCookie(t *testing.T, a *auth.Service) *http.Cookie {
	t.Helper()
	w := httptest.NewRecorder()
	if err := a.CreateSession(w, httptest.NewRequest("POST", "/auth/login/finish", nil), "test", 1); err != nil {
		t.Fatal(err)
	}
	cs := w.Result().Cookies()
	if len(cs) == 0 {
		t.Fatal("no session cookie")
	}
	return cs[0]
}
