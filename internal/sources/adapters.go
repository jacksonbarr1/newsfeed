package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/safehttp"
	"github.com/mmcdole/gofeed"
	ext "github.com/mmcdole/gofeed/extensions"
)

// Item is one fetched entry, before it is stored.
type Item struct {
	ExternalID    string
	Title         string
	URL           string
	DiscussionURL string
	Summary       string
	ImageURL      string
	Author        string
	Published     time.Time
	Score         *float64
	Comments      *int
}

// Adapter fetches one kind of source.
type Adapter interface {
	Label() string
	NeedsURL() bool
	Scored() bool
	Fetch(ctx context.Context, c *http.Client, s Source) ([]Item, error)
}

// Adapters is the registry of source kinds. A new kind is one file that adds itself here.
var Adapters = map[string]Adapter{
	"rss":      rssAdapter{},
	"hn":       hnAdapter{},
	"lobsters": lobstersAdapter{},
	"apod":     apodAdapter{},
}

const (
	feedLimit    = 8 << 20
	summaryRunes = 280
)

// ---------- RSS / Atom / JSON Feed ----------

type rssAdapter struct{}

func (rssAdapter) Label() string  { return "RSS / Atom feed" }
func (rssAdapter) NeedsURL() bool { return true }
func (rssAdapter) Scored() bool   { return false }

func (rssAdapter) Fetch(ctx context.Context, c *http.Client, s Source) ([]Item, error) {
	body, err := safehttp.Get(ctx, c, s.URL, feedLimit,
		"application/rss+xml, application/atom+xml, application/feed+json, application/xml;q=0.9, */*;q=0.5")
	if err != nil {
		return nil, err
	}
	feed, err := gofeed.NewParser().ParseString(string(body))
	if err != nil {
		return nil, fmt.Errorf("parse feed: %w", err)
	}
	var out []Item
	for _, fi := range feed.Items {
		link := resolve(feed.Link, fi.Link)
		if link == "" && len(fi.Links) > 0 {
			link = resolve(feed.Link, fi.Links[0])
		}
		id := fi.GUID
		if id == "" {
			id = link
		}
		if id == "" || strings.TrimSpace(fi.Title) == "" {
			continue
		}
		it := Item{
			ExternalID: id,
			Title:      PlainText(fi.Title, 300),
			URL:        link,
			Summary:    PlainText(firstNonEmpty(fi.Description, mediaText(fi, "description"), fi.Content), summaryRunes),
			ImageURL:   itemImage(fi),
		}
		if len(fi.Authors) > 0 && fi.Authors[0] != nil {
			it.Author = fi.Authors[0].Name
		}
		switch {
		case fi.PublishedParsed != nil:
			it.Published = *fi.PublishedParsed
		case fi.UpdatedParsed != nil:
			it.Published = *fi.UpdatedParsed
		}
		out = append(out, it)
	}
	return out, nil
}

func resolve(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if !r.IsAbs() && base != "" {
		if b, err := url.Parse(base); err == nil {
			r = b.ResolveReference(r)
		}
	}
	return r.String()
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// mediaText reads media:group/media:<name> (YouTube puts descriptions there).
func mediaText(fi *gofeed.Item, name string) string {
	m := fi.Extensions["media"]
	if m == nil {
		return ""
	}
	if exts := m[name]; len(exts) > 0 {
		return exts[0].Value
	}
	for _, g := range m["group"] {
		if exts := g.Children[name]; len(exts) > 0 {
			return exts[0].Value
		}
	}
	return ""
}

func itemImage(fi *gofeed.Item) string {
	if fi.Image != nil && fi.Image.URL != "" {
		return fi.Image.URL
	}
	for _, e := range fi.Enclosures {
		if strings.HasPrefix(e.Type, "image/") {
			return e.URL
		}
	}
	if m := fi.Extensions["media"]; m != nil {
		try := func(name string, src map[string][]ext.Extension) string {
			for _, e := range src[name] {
				if u := e.Attrs["url"]; u != "" {
					if name == "content" && e.Attrs["medium"] != "" && e.Attrs["medium"] != "image" {
						continue
					}
					return u
				}
			}
			return ""
		}
		if u := try("thumbnail", m); u != "" {
			return u
		}
		for _, g := range m["group"] {
			if u := try("thumbnail", g.Children); u != "" {
				return u
			}
		}
		if u := try("content", m); u != "" {
			return u
		}
	}
	return ""
}

// ---------- Hacker News (Algolia API) ----------

type hnAdapter struct{}

func (hnAdapter) Label() string  { return "Hacker News (points threshold)" }
func (hnAdapter) NeedsURL() bool { return false }
func (hnAdapter) Scored() bool   { return true }

func (hnAdapter) Fetch(ctx context.Context, c *http.Client, s Source) ([]Item, error) {
	since := time.Now().Add(-time.Duration(s.MaxAgeHours) * time.Hour).Unix()
	minPts := int(s.MinScore)
	if minPts < 1 {
		minPts = 1
	}
	u := fmt.Sprintf("https://hn.algolia.com/api/v1/search_by_date?tags=story&hitsPerPage=200&numericFilters=%s",
		url.QueryEscape(fmt.Sprintf("created_at_i>%d,points>=%d", since, minPts)))
	body, err := safehttp.Get(ctx, c, u, feedLimit, "application/json")
	if err != nil {
		return nil, err
	}
	var res struct {
		Hits []struct {
			ObjectID    string `json:"objectID"`
			Title       string `json:"title"`
			URL         string `json:"url"`
			Author      string `json:"author"`
			Points      int    `json:"points"`
			NumComments int    `json:"num_comments"`
			CreatedAtI  int64  `json:"created_at_i"`
			StoryText   string `json:"story_text"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, fmt.Errorf("parse HN response: %w", err)
	}
	out := make([]Item, 0, len(res.Hits))
	for _, h := range res.Hits {
		disc := "https://news.ycombinator.com/item?id=" + h.ObjectID
		link := h.URL
		if link == "" {
			link = disc
		}
		pts, nc := float64(h.Points), h.NumComments
		out = append(out, Item{
			ExternalID: h.ObjectID, Title: h.Title, URL: link, DiscussionURL: disc, Author: h.Author,
			Summary: PlainText(h.StoryText, summaryRunes), Published: time.Unix(h.CreatedAtI, 0),
			Score: &pts, Comments: &nc,
		})
	}
	return out, nil
}

// ---------- Lobsters (hottest.json) ----------

type lobstersAdapter struct{}

func (lobstersAdapter) Label() string  { return "Lobsters (score)" }
func (lobstersAdapter) NeedsURL() bool { return false }
func (lobstersAdapter) Scored() bool   { return true }

func (lobstersAdapter) Fetch(ctx context.Context, c *http.Client, s Source) ([]Item, error) {
	u := "https://lobste.rs/hottest.json"
	if tag := s.Option("tag"); tag != "" {
		u = "https://lobste.rs/t/" + url.PathEscape(tag) + ".json"
	}
	body, err := safehttp.Get(ctx, c, u, feedLimit, "application/json")
	if err != nil {
		return nil, err
	}
	var stories []struct {
		ShortID      string   `json:"short_id"`
		Title        string   `json:"title"`
		URL          string   `json:"url"`
		Score        int      `json:"score"`
		CommentCount int      `json:"comment_count"`
		CommentsURL  string   `json:"comments_url"`
		CreatedAt    string   `json:"created_at"`
		Description  string   `json:"description"`
		Tags         []string `json:"tags"`
	}
	if err := json.Unmarshal(body, &stories); err != nil {
		return nil, fmt.Errorf("parse Lobsters response: %w", err)
	}
	out := make([]Item, 0, len(stories))
	for _, st := range stories {
		if float64(st.Score) < s.MinScore {
			continue
		}
		link := st.URL
		if link == "" {
			link = st.CommentsURL
		}
		t, _ := time.Parse(time.RFC3339, st.CreatedAt)
		sc, nc := float64(st.Score), st.CommentCount
		summary := PlainText(st.Description, summaryRunes)
		if summary == "" && len(st.Tags) > 0 {
			summary = strings.Join(st.Tags, " · ")
		}
		out = append(out, Item{
			ExternalID: st.ShortID, Title: st.Title, URL: link, DiscussionURL: st.CommentsURL,
			Summary: summary, Published: t, Score: &sc, Comments: &nc,
		})
	}
	return out, nil
}

// ---------- NASA Astronomy Picture of the Day ----------

type apodAdapter struct{}

func (apodAdapter) Label() string  { return "NASA APOD (science.nasa.gov)" }
func (apodAdapter) NeedsURL() bool { return false }
func (apodAdapter) Scored() bool   { return false }

// APOD moved to NASA's WordPress site; the api.nasa.gov endpoint was archived 2026-12-01.
const apodFeedURL = "https://science.nasa.gov/wp-json/wp/v2/apod-basic?per_page=3"

func (apodAdapter) Fetch(ctx context.Context, c *http.Client, s Source) ([]Item, error) {
	items, feedErr := apodFeed(ctx, c)
	if feedErr == nil {
		return items, nil
	}
	// Fall back to reading today's entry from the APOD page.
	items, pageErr := apodPage(ctx, c)
	if pageErr != nil {
		return nil, fmt.Errorf("feed: %v; page: %v", feedErr, pageErr)
	}
	return items, nil
}

func apodLink(t time.Time) string { return "https://science.nasa.gov/apod/?date=" + t.Format("060102") }

// apodThumb turns a full-size asset URL into NASA's resized ~200px variant.
func apodThumb(hd string) string {
	low := strings.ToLower(hd)
	if !strings.Contains(hd, "/content/dam/") ||
		!(strings.HasSuffix(low, ".jpg") || strings.HasSuffix(low, ".jpeg") || strings.HasSuffix(low, ".png") ||
			strings.HasSuffix(low, ".gif") || strings.HasSuffix(low, ".webp")) {
		return ""
	}
	return strings.Replace(hd, "/content/dam/", "/dynamicimage/assets/", 1) + "?w=200&h=200&fit=clip"
}

func apodFeed(ctx context.Context, c *http.Client) ([]Item, error) {
	body, err := safehttp.Get(ctx, c, apodFeedURL, feedLimit, "application/json")
	if err != nil {
		return nil, err
	}
	var days []struct {
		Date        string `json:"date"`
		Title       string `json:"title"`
		Permalink   string `json:"permalink"`
		MediaType   string `json:"media_type"`
		Explanation string `json:"explanation"`
		Credit      string `json:"credit"`
		HDURL       string `json:"hdurl"`
	}
	if err := json.Unmarshal(body, &days); err != nil {
		return nil, fmt.Errorf("parse APOD feed: %w", err)
	}
	if len(days) == 0 {
		return nil, fmt.Errorf("APOD feed returned no entries")
	}
	var out []Item
	for _, d := range days {
		t, err := time.Parse("2006-01-02", d.Date)
		if err != nil || strings.TrimSpace(d.Title) == "" {
			continue
		}
		link := d.Permalink
		if link == "" {
			link = apodLink(t)
		}
		summary := strings.TrimSpace(strings.TrimPrefix(PlainText(d.Explanation, summaryRunes+20), "Explanation:"))
		out = append(out, Item{
			ExternalID: d.Date, Title: PlainText(d.Title, 300), URL: link,
			Summary:  PlainText(summary, summaryRunes),
			ImageURL: apodThumb(d.HDURL), Author: PlainText(d.Credit, 120),
			Published: t.Add(5 * time.Hour), // APOD days are US Eastern
		})
	}
	return out, nil
}

var (
	apodH2  = regexp.MustCompile(`(?s)<h2[^>]*>(.*?)</h2>`)
	apodImg = regexp.MustCompile(`<img[^>]+src="(https://assets\.science\.nasa\.gov/[^"]*/cds/apod/[^"]+)"`)
	tagRe   = regexp.MustCompile(`<[^>]+>`)
)

// apodPage reads today's entry from science.nasa.gov/apod/ (no summary available).
func apodPage(ctx context.Context, c *http.Client) ([]Item, error) {
	body, err := safehttp.Get(ctx, c, "https://science.nasa.gov/apod/", 4<<20, "text/html")
	if err != nil {
		return nil, err
	}
	page := string(body)
	title := ""
	for _, m := range apodH2.FindAllStringSubmatch(page, 5) {
		t := strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(m[1], "")))
		if t != "" && !strings.EqualFold(t, "Suggested Searches") {
			title = t
			break
		}
	}
	if title == "" {
		return nil, fmt.Errorf("no title found on the APOD page (layout changed?)")
	}
	img := ""
	if m := apodImg.FindStringSubmatch(page); m != nil {
		img = html.UnescapeString(m[1])
	}
	et, _ := time.LoadLocation("America/New_York")
	now := time.Now().In(et)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, et)
	return []Item{{
		ExternalID: day.Format("2006-01-02"), Title: title, URL: apodLink(day), ImageURL: img, Published: day,
	}}, nil
}
