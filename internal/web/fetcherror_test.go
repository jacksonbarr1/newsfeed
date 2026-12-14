package web

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
	"github.com/jacksonbarr1/newsfeed/internal/db"
	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

func TestFriendlyError(t *testing.T) {
	for raw, want := range map[string]string{
		`Get "https://jvns.ca/atom.xml": dial tcp: lookup jvns.ca on 127.0.0.11:53: server misbehaving`: "temporary DNS problem",
		`Get "https://x.example/feed": dial tcp: lookup x.example on 127.0.0.11:53: no such host`:       "domain not found",
		`Get "https://x.example/feed": dial tcp 1.2.3.4:443: i/o timeout`:                               "too long",
		`Get "https://x.example/feed": context deadline exceeded (Client.Timeout exceeded)`:             "too long",
		`HTTP 403 from www.skyandtelescope.com`:                                                         "refused access",
		`HTTP 404 from x.example`:                                                                       "moved",
		`HTTP 503 from x.example`:                                                                       "server error (503)",
		`HTTP 429 from x.example`:                                                                       "rate limited",
		`parse feed: XML syntax error on line 1: invalid character entity &nbsp;`:                       "isn't a readable feed",
		`Get "http://10.0.0.1/": dial tcp: destination address is not public: 10.0.0.1`:                 "private network",
		`Get "https://x.example/": tls: failed to verify certificate: x509: certificate has expired`:    "certificate",
		`response from x.example exceeds 8388608 bytes`:                                                 "too large",
		`unknown source type reddit`:                                                                    "isn't supported",
		`something new`:                                                                                 "Fetch failed.",
	} {
		got := friendlyError(raw)
		if !strings.Contains(got, want) {
			t.Errorf("friendlyError(%q) = %q, want it to contain %q", raw, got, want)
		}
		for _, leak := range []string{"Get \"", "dial tcp", "127.0.0.11", "x509"} {
			if strings.Contains(got, leak) {
				t.Errorf("friendlyError(%q) = %q leaks %q", raw, got, leak)
			}
		}
	}
}

func TestSourceRetry(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	raw := `Get "https://jvns.ca/atom.xml": dial tcp: lookup jvns.ca on 127.0.0.11:53: server misbehaving`
	if _, err := d.Exec(`INSERT INTO sources(id, name, kind, url, created_at, last_error, next_fetch_at) VALUES (1, 'Julia Evans', 'rss', 'https://jvns.ca/atom.xml', 0, ?, 9999999999)`, raw); err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(d, "https://newsfeed.example")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(d, a, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	h, cookie := s.Handler(), loginCookie(t, a)
	do := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.AddCookie(cookie)
		if method == "POST" {
			r.Header.Set("Origin", "https://newsfeed.example")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// The list shows the plain sentence and a retry button, never the raw error.
	body := do("GET", "/admin/sources").Body.String()
	if !strings.Contains(body, "temporary DNS problem") || !strings.Contains(body, `action="/admin/sources/1/retry"`) {
		t.Error("sources list: missing friendly error or retry button")
	}
	if strings.Contains(body, "127.0.0.11") || strings.Contains(body, "dial tcp") {
		t.Error("sources list leaks the raw error")
	}

	// No fetcher: the retry only schedules the next fetch.
	if w := do("POST", "/admin/sources/1/retry"); w.Code != 303 || !strings.HasSuffix(w.Header().Get("Location"), "ok=retry-queued") {
		t.Errorf("queued retry: %d %s", w.Code, w.Header().Get("Location"))
	}
	var next int64
	d.QueryRow(`SELECT next_fetch_at FROM sources WHERE id = 1`).Scan(&next)
	if next != 0 {
		t.Errorf("next_fetch_at = %d, want 0", next)
	}

	// A fetch that still fails, then one that works (the fake stands in for the collector).
	fail := true
	s.Fetch = func(ctx context.Context, src sources.Source) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("retry fetch has no deadline")
		}
		msg := ""
		if fail {
			msg = "HTTP 503 from jvns.ca"
		}
		d.Exec(`UPDATE sources SET last_error = ? WHERE id = ?`, msg, src.ID)
	}
	if w := do("POST", "/admin/sources/1/retry"); !strings.HasSuffix(w.Header().Get("Location"), "ok=retry-failed") {
		t.Errorf("failing retry: %s", w.Header().Get("Location"))
	}
	fail = false
	if w := do("POST", "/admin/sources/1/retry"); !strings.HasSuffix(w.Header().Get("Location"), "ok=retry-ok") {
		t.Errorf("working retry: %s", w.Header().Get("Location"))
	}
	if body := do("GET", "/admin/sources?ok=retry-ok").Body.String(); !strings.Contains(body, "works again") || strings.Contains(body, `/retry"`) {
		t.Error("after a good retry: want the ok message and no retry button")
	}
	if w := do("POST", "/admin/sources/99/retry"); w.Code != 404 {
		t.Errorf("unknown source: %d", w.Code)
	}
}
