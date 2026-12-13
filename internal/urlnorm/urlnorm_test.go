package urlnorm

import "testing"

func TestCanonical(t *testing.T) {
	same := [][2]string{
		{"https://www.example.com/a/b/?utm_source=hn&id=3", "http://example.com/a/b?id=3"},
		{"https://example.com/post/amp", "https://example.com/post"},
		{"https://example.com/x?b=2&a=1&fbclid=zzz", "https://EXAMPLE.com/x?a=1&b=2"},
		{"https://example.com/x#frag", "https://example.com/x"},
		{"https://example.com:443/x", "https://example.com/x"},
	}
	for _, c := range same {
		if a, b := Canonical(c[0]), Canonical(c[1]); a != b {
			t.Errorf("%q -> %q, %q -> %q: want equal", c[0], a, c[1], b)
		}
	}
	if Canonical("https://example.com/a?id=1") == Canonical("https://example.com/a?id=2") {
		t.Error("different ids must not collide")
	}
}

func TestSafeLink(t *testing.T) {
	for in, want := range map[string]string{
		"https://a.com/x":     "https://a.com/x",
		"javascript:alert(1)": "",
		"/relative":           "",
		"ftp://a.com/":        "",
		" http://a.com/y ":    "http://a.com/y",
	} {
		if got := SafeLink(in); got != want {
			t.Errorf("SafeLink(%q) = %q, want %q", in, got, want)
		}
	}
}
