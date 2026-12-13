package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
)

func TestCheckOrigin(t *testing.T) {
	s := &Server{Auth: &auth.Service{Origin: "https://newsfeed.example"}}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	h := s.checkOrigin(ok)
	cases := []struct {
		name, method, origin, site string
		want                       int
	}{
		{"get always ok", "GET", "", "", 204},
		{"own origin", "POST", "https://newsfeed.example", "same-origin", 204},
		{"form with Origin null, same-origin fetch metadata", "POST", "null", "same-origin", 204},
		{"no Origin, same-origin fetch metadata", "POST", "", "same-origin", 204},
		{"other site", "POST", "https://evil.example", "cross-site", 403},
		{"Origin null from another site", "POST", "null", "cross-site", 403},
		{"no headers at all (curl)", "POST", "", "", 403},
		{"spoofed site header but foreign Origin", "POST", "https://evil.example", "same-origin", 403},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "/admin/settings", nil)
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.site != "" {
			r.Header.Set("Sec-Fetch-Site", c.site)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: got %d, want %d", c.name, w.Code, c.want)
		}
	}
}
