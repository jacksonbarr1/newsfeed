// Package urlnorm canonicalizes article URLs so the same story from several
// sources can be recognised as one item.
package urlnorm

import (
	"net/url"
	"sort"
	"strings"
)

var dropParams = map[string]bool{
	"fbclid": true, "gclid": true, "dclid": true, "msclkid": true, "mc_cid": true, "mc_eid": true,
	"ref": true, "ref_src": true, "ref_url": true, "referrer": true, "cmpid": true, "s_cid": true,
	"amp": true, "outputtype": true, "share": true, "si": true, "igshid": true, "_hsenc": true, "_hsmi": true,
}

// Canonical returns a normalized form of raw for duplicate detection.
// It is not meant to be fetched. Unparseable input is returned lowercased.
func Canonical(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	host = strings.TrimPrefix(host, "m.")
	host = strings.TrimPrefix(host, "amp.")
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		host += ":" + p
	}
	path := u.EscapedPath()
	path = strings.TrimSuffix(path, "/amp")
	path = strings.TrimSuffix(path, "/amp/")
	path = strings.TrimSuffix(path, "/")
	path = strings.TrimSuffix(path, "/index.html")

	q := u.Query()
	keys := make([]string, 0, len(q))
	for k := range q {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "utm_") || dropParams[lk] {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(host)
	b.WriteString(path)
	for i, k := range keys {
		if i == 0 {
			b.WriteByte('?')
		} else {
			b.WriteByte('&')
		}
		vals := q[k]
		sort.Strings(vals)
		b.WriteString(url.QueryEscape(k))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(strings.Join(vals, ",")))
	}
	return b.String()
}

// SafeLink returns raw if it is an absolute http(s) URL, else "".
// Only such links are stored, so a feed can never inject javascript: URLs.
func SafeLink(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

// Domain returns the display host of raw without "www.".
func Domain(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}
