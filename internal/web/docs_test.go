package web

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jacksonbarr1/newsfeed"
	"github.com/jacksonbarr1/newsfeed/internal/auth"
	"github.com/jacksonbarr1/newsfeed/internal/db"
)

func TestDocsPage(t *testing.T) {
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

	// Signed out: redirected to sign-in like every other private page.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/docs", nil))
	if w.Code != 303 {
		t.Errorf("signed out: %d, want 303", w.Code)
	}

	r := httptest.NewRequest("GET", "/docs", nil)
	r.AddCookie(loginCookie(t, a))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	if w.Code != 200 {
		t.Fatalf("GET /docs: %d", w.Code)
	}
	for _, want := range []string{`id="balance"`, `id="changelog"`, `id="cl-0-6-0-2026-12-13"`, `href="/docs" class="on"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}

	// Every in-page link in the guide and changelog points at an anchor that exists.
	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(`id="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		ids[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`href="#([^"]+)"`).FindAllStringSubmatch(body, -1) {
		if !ids[m[1]] {
			t.Errorf("broken in-page link #%s", m[1])
		}
	}

	// The changelog documents the version being built (catches a release without an entry).
	if !strings.Contains(newsfeed.Changelog, "## 0.6.1") {
		t.Error("CHANGELOG.md has no 0.6.1 entry")
	}
}
