package sources

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// PlainText strips HTML, collapses whitespace and truncates to max runes.
func PlainText(s string, max int) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(s))
	skip := 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.StartTagToken, html.EndTagToken:
			name, _ := z.TagName()
			if string(name) == "script" || string(name) == "style" {
				if tt == html.StartTagToken {
					skip++
				} else if skip > 0 {
					skip--
				}
			}
			b.WriteByte(' ')
		case html.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if utf8.RuneCountInString(out) > max {
		r := []rune(out)[:max]
		cut := string(r)
		if i := strings.LastIndexByte(cut, ' '); i > max/2 {
			cut = cut[:i]
		}
		out = strings.TrimRight(cut, " ,.;:") + "…"
	}
	return out
}

// Pattern matches text case-insensitively, as a substring or (written /…/) a regex.
// An empty pattern matches nothing.
type Pattern struct {
	sub string
	re  *regexp.Regexp
}

var patCache sync.Map

// CompilePattern parses a pattern string.
func CompilePattern(p string) (*Pattern, error) {
	p = strings.TrimSpace(p)
	if v, ok := patCache.Load(p); ok {
		return v.(*Pattern), nil
	}
	var pt Pattern
	if len(p) >= 2 && strings.HasPrefix(p, "/") && strings.HasSuffix(p, "/") {
		re, err := regexp.Compile("(?i)" + p[1:len(p)-1])
		if err != nil {
			return nil, fmt.Errorf("bad regex %s: %v", p, err)
		}
		pt.re = re
	} else {
		pt.sub = strings.ToLower(p)
	}
	patCache.Store(p, &pt)
	return &pt, nil
}

// Match reports whether text matches. Empty patterns never match.
func (p *Pattern) Match(text string) bool {
	if p == nil {
		return false
	}
	if p.re != nil {
		return p.re.MatchString(text)
	}
	return p.sub != "" && strings.Contains(strings.ToLower(text), p.sub)
}

// Empty reports whether the pattern matches nothing.
func (p *Pattern) Empty() bool { return p == nil || (p.re == nil && p.sub == "") }
