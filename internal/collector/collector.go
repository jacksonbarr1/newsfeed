// Package collector fetches due sources in the background and stores new
// items in the hidden pool. Nothing it does is visible until an edition is built.
package collector

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/safehttp"
	"github.com/jacksonbarr1/newsfeed/internal/sources"
	"github.com/jacksonbarr1/newsfeed/internal/urlnorm"
)

// Collector runs the fetch loop.
type Collector struct {
	DB     *sql.DB
	Client *http.Client
	Log    *slog.Logger

	firstPass sync.Once
	ready     chan struct{}
}

// New returns a collector.
func New(d *sql.DB, log *slog.Logger) *Collector {
	return &Collector{DB: d, Client: safehttp.NewClient(30 * time.Second), Log: log, ready: make(chan struct{})}
}

// Ready is closed after the first pass over due sources finishes.
func (c *Collector) Ready() <-chan struct{} { return c.ready }

// Run fetches due sources every minute until ctx ends.
func (c *Collector) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		c.RunDue(ctx)
		c.firstPass.Do(func() { close(c.ready) })
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunDue fetches every enabled source whose next fetch time has passed.
func (c *Collector) RunDue(ctx context.Context) {
	all, err := sources.List(c.DB)
	if err != nil {
		c.Log.Error("list sources", "err", err)
		return
	}
	now := time.Now().Unix()
	for _, s := range all {
		if ctx.Err() != nil {
			return
		}
		if !s.Enabled || s.NextFetchAt > now {
			continue
		}
		c.FetchOne(ctx, s)
	}
}

// FetchOne fetches one source and stores its items.
func (c *Collector) FetchOne(ctx context.Context, s sources.Source) {
	ad, ok := sources.Adapters[s.Kind]
	start := time.Now()
	var items []sources.Item
	var err error
	if !ok {
		err = errUnknownKind(s.Kind)
	} else {
		fctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		items, err = ad.Fetch(fctx, c.Client, s)
		cancel()
	}
	newCount := 0
	if err == nil {
		newCount, err = c.store(s, items)
	}
	now := time.Now().Unix()
	next := now + int64(s.FetchIntervalMin)*60
	if err != nil {
		c.Log.Warn("fetch failed", "source", s.Name, "err", err)
		_, _ = c.DB.Exec(`UPDATE sources SET last_fetch_at=?, last_error=?, next_fetch_at=? WHERE id=?`,
			now, truncate(err.Error(), 500), next, s.ID)
		return
	}
	q := `UPDATE sources SET last_fetch_at=?, last_ok_at=?, last_error='', next_fetch_at=? WHERE id=?`
	args := []any{now, now, next, s.ID}
	if newCount > 0 {
		q = `UPDATE sources SET last_fetch_at=?, last_ok_at=?, last_error='', next_fetch_at=?, last_new_at=? WHERE id=?`
		args = []any{now, now, next, now, s.ID}
	}
	_, _ = c.DB.Exec(q, args...)
	c.Log.Info("fetched", "source", s.Name, "items", len(items), "new", newCount, "ms", time.Since(start).Milliseconds())
}

type errUnknownKind string

func (e errUnknownKind) Error() string { return "unknown source type " + string(e) }

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// store upserts items; returns how many were new.
func (c *Collector) store(s sources.Source, items []sources.Item) (int, error) {
	now := time.Now()
	oldest := now.Add(-time.Duration(s.MaxAgeHours) * time.Hour)
	tx, err := c.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	newCount := 0
	for _, it := range items {
		link := urlnorm.SafeLink(it.URL)
		disc := urlnorm.SafeLink(it.DiscussionURL)
		if link == "" {
			link = disc
		}
		title := strings.TrimSpace(it.Title)
		if link == "" || title == "" || it.ExternalID == "" {
			continue
		}
		pub := it.Published
		if pub.IsZero() || pub.After(now.Add(time.Hour)) {
			pub = now
		}
		var id int64
		err := tx.QueryRow(`SELECT id FROM items WHERE source_id=? AND external_id=?`, s.ID, it.ExternalID).Scan(&id)
		switch {
		case err == nil:
			// Known item: refresh fields that change over time.
			if _, err := tx.Exec(`UPDATE items SET score=?, comments=?, title=? WHERE id=?`,
				it.Score, it.Comments, title, id); err != nil {
				return 0, err
			}
			continue
		case err != sql.ErrNoRows:
			return 0, err
		}
		if pub.Before(oldest) {
			continue // backlog from a feed's history: never a candidate, don't store
		}
		canon := urlnorm.Canonical(link)
		var dupOf sql.NullInt64
		_ = tx.QueryRow(`SELECT id FROM items WHERE canonical_url=? AND source_id<>? AND dup_of IS NULL
			AND first_seen_at>=? ORDER BY first_seen_at LIMIT 1`, canon, s.ID, now.Add(-7*24*time.Hour).Unix()).Scan(&dupOf)
		if _, err := tx.Exec(`INSERT INTO items (source_id, external_id, canonical_url, url, discussion_url, title, summary,
			image_url, author, published_at, first_seen_at, score, comments, dup_of)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			s.ID, it.ExternalID, canon, link, disc, title, it.Summary, urlnorm.SafeLink(it.ImageURL), it.Author,
			pub.Unix(), now.Unix(), it.Score, it.Comments, dupOf); err != nil {
			return 0, err
		}
		newCount++
	}
	return newCount, tx.Commit()
}
