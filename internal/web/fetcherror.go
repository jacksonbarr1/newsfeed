package web

import (
	"regexp"
	"strings"
)

var reHTTPStatus = regexp.MustCompile(`\bHTTP (\d{3})\b`)

// friendlyError turns a stored fetch error (Go error text, kept as-is in the
// database and the log) into one plain sentence for the admin UI and /api/health.
func friendlyError(raw string) string {
	e := strings.ToLower(raw)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(e, s) {
				return true
			}
		}
		return false
	}
	if m := reHTTPStatus.FindStringSubmatch(raw); m != nil {
		switch m[1] {
		case "401", "403":
			return "The site refused access (it may block feed readers)."
		case "404", "410":
			return "Feed not found: it may have moved or been removed."
		case "406":
			return "The site refused the request (it may block feed readers)."
		case "429":
			return "The site asked us to slow down (rate limited)."
		}
		if m[1][0] == '5' {
			return "The site had a server error (" + m[1] + ")."
		}
		return "The site answered with an unexpected status (" + m[1] + ")."
	}
	switch {
	case has("no such host"):
		return "The site's address doesn't exist (domain not found)."
	case has("lookup "):
		return "Couldn't look up the site's address (temporary DNS problem)."
	case has("not public"):
		return "Blocked: the address points to a private network."
	case has("deadline exceeded", "timeout", "timed out"):
		return "The site took too long to respond."
	case has("connection refused"):
		return "The site refused the connection."
	case has("connection reset", "eof", "broken pipe"):
		return "The connection dropped before the feed arrived."
	case has("network is unreachable", "no route to host"):
		return "The site couldn't be reached from here."
	case has("x509", "certificate", "tls:"):
		return "The site's security certificate wasn't accepted."
	case has("exceeds"):
		return "The feed is too large (over 8 MB)."
	case has("redirect"):
		return "The site redirected too often or to an unsupported address."
	case has("parse", "xml", "json", "no entries", "no title"):
		return "The response isn't a readable feed (the site may have changed)."
	case has("unknown source type"):
		return "This source type isn't supported."
	}
	return "Fetch failed."
}
