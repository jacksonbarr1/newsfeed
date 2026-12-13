package edition

import (
	"database/sql"
	"sort"
	"strconv"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/urlnorm"
)

// Link is an extra discussion link from a duplicate source.
type Link struct {
	Label string
	URL   string
}

// ItemView is one shown item.
type ItemView struct {
	ID            int64
	Title         string
	URL           string
	DiscussionURL string
	Summary       string
	ImageURL      string
	Domain        string
	SourceName    string
	SourceKind    string
	Section       string
	SectionPos    int
	Followed      bool
	Comments      sql.NullInt64
	Score         sql.NullFloat64
	Published     int64
	Opened        bool
	Dismissed     bool
	Rank          float64
	Reason        string
	Position      int
	Extra         []Link
}

// Read reports whether the item counts as read.
func (i ItemView) Read() bool { return i.Opened || i.Dismissed }

// Group is a newspaper section.
type Group struct {
	Name  string
	Items []ItemView
}

// View is a full edition.
type View struct {
	ID          int64
	Kind        string
	ScheduledAt time.Time
	Groups      []Group
	Total       int
	Unread      int
	Cut         int
}

// Summary is one row of the editions list.
type Summary struct {
	ID          int64
	Kind        string
	ScheduledAt time.Time
	Total       int
	Unread      int
}

// LatestID returns the newest edition's ID.
func LatestID(d *sql.DB) (int64, bool) {
	var id int64
	if err := d.QueryRow(`SELECT id FROM editions ORDER BY scheduled_at DESC LIMIT 1`).Scan(&id); err != nil {
		return 0, false
	}
	return id, true
}

// Load reads one edition. layout is "sections" or "list".
func Load(d *sql.DB, id int64, layout string, loc *time.Location) (View, error) {
	var v View
	var sched int64
	if err := d.QueryRow(`SELECT id, kind, scheduled_at FROM editions WHERE id=?`, id).Scan(&v.ID, &v.Kind, &sched); err != nil {
		return v, err
	}
	v.ScheduledAt = time.Unix(sched, 0).In(loc)
	rows, err := d.Query(`SELECT i.id, i.title, i.url, i.discussion_url, i.summary, i.image_url, s.name, s.kind,
			COALESCE(sec.name, ''), COALESCE(sec.position, 9999), s.mode = 'followed', i.comments, i.score, i.published_at,
			i.opened_at IS NOT NULL, i.dismissed_at IS NOT NULL, ei.rank_score, ei.reason, ei.position, ei.status
		FROM edition_items ei
		JOIN items i ON i.id = ei.item_id
		JOIN sources s ON s.id = i.source_id
		LEFT JOIN sections sec ON sec.id = s.section_id
		WHERE ei.edition_id = ?
		ORDER BY ei.position`, id)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	var items []ItemView
	for rows.Next() {
		var it ItemView
		var status string
		if err := rows.Scan(&it.ID, &it.Title, &it.URL, &it.DiscussionURL, &it.Summary, &it.ImageURL, &it.SourceName,
			&it.SourceKind, &it.Section, &it.SectionPos, &it.Followed, &it.Comments, &it.Score, &it.Published,
			&it.Opened, &it.Dismissed, &it.Rank, &it.Reason, &it.Position, &status); err != nil {
			return v, err
		}
		if status == "cut" {
			v.Cut++
			continue
		}
		it.Domain = urlnorm.Domain(it.URL)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return v, err
	}
	rows.Close()
	for i := range items {
		items[i].Extra, _ = extraLinks(d, items[i].ID)
		v.Total++
		if !items[i].Read() {
			v.Unread++
		}
	}
	if layout == "list" {
		v.Groups = []Group{{Items: items}}
		return v, nil
	}
	sort.SliceStable(items, func(a, b int) bool {
		if items[a].SectionPos != items[b].SectionPos {
			return items[a].SectionPos < items[b].SectionPos
		}
		return items[a].Position < items[b].Position
	})
	for _, it := range items {
		name := it.Section
		if name == "" {
			name = "Other"
		}
		if n := len(v.Groups); n == 0 || v.Groups[n-1].Name != name {
			v.Groups = append(v.Groups, Group{Name: name})
		}
		g := &v.Groups[len(v.Groups)-1]
		g.Items = append(g.Items, it)
	}
	return v, nil
}

func extraLinks(d *sql.DB, id int64) ([]Link, error) {
	rows, err := d.Query(`SELECT s.name, i.discussion_url, i.comments FROM items i JOIN sources s ON s.id = i.source_id
		WHERE i.dup_of = ? AND i.discussion_url <> ''`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		var name, u string
		var c sql.NullInt64
		if err := rows.Scan(&name, &u, &c); err != nil {
			return nil, err
		}
		label := name
		if c.Valid {
			label = name + " " + strconv.FormatInt(c.Int64, 10)
		}
		out = append(out, Link{Label: label, URL: u})
	}
	return out, rows.Err()
}

// List returns all retained editions, newest first, with unread counts.
func List(d *sql.DB, loc *time.Location) ([]Summary, error) {
	rows, err := d.Query(`SELECT e.id, e.kind, e.scheduled_at,
			COUNT(ei.item_id),
			COALESCE(SUM(CASE WHEN i.opened_at IS NULL AND i.dismissed_at IS NULL THEN 1 ELSE 0 END), 0)
		FROM editions e
		LEFT JOIN edition_items ei ON ei.edition_id = e.id AND ei.status = 'shown'
		LEFT JOIN items i ON i.id = ei.item_id
		GROUP BY e.id ORDER BY e.scheduled_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Summary
	for rows.Next() {
		var s Summary
		var t int64
		if err := rows.Scan(&s.ID, &s.Kind, &t, &s.Total, &s.Unread); err != nil {
			return nil, err
		}
		s.ScheduledAt = time.Unix(t, 0).In(loc)
		out = append(out, s)
	}
	return out, rows.Err()
}

// Open marks an item opened and returns where to send the browser.
// discussion selects the discussion link instead of the article.
func Open(d *sql.DB, id int64, discussion bool) (string, error) {
	var u, disc string
	if err := d.QueryRow(`SELECT url, discussion_url FROM items WHERE id=?`, id).Scan(&u, &disc); err != nil {
		return "", err
	}
	if discussion && disc != "" {
		u = disc
	}
	now := time.Now().Unix()
	if _, err := d.Exec(`UPDATE items SET opened_at = COALESCE(opened_at, ?) WHERE id=?`, now, id); err != nil {
		return "", err
	}
	_, err := d.Exec(`UPDATE facts SET opened = 1 WHERE item_id = ?`, id)
	return u, err
}

// SetRead marks an item read or unread. An item is read once it is opened or dismissed.
// Marking read without opening dismisses it (an opened item is left as is). Marking unread
// clears both. The facts table keeps whether it was ever opened (history for stats and
// ranking) but forgets the dismissal.
func SetRead(d *sql.DB, id int64, read bool) error {
	if read {
		if _, err := d.Exec(`UPDATE items SET dismissed_at = ? WHERE id = ? AND opened_at IS NULL AND dismissed_at IS NULL`,
			time.Now().Unix(), id); err != nil {
			return err
		}
		_, err := d.Exec(`UPDATE facts SET dismissed = 1 WHERE item_id = ? AND opened = 0`, id)
		return err
	}
	if _, err := d.Exec(`UPDATE items SET opened_at = NULL, dismissed_at = NULL WHERE id = ?`, id); err != nil {
		return err
	}
	_, err := d.Exec(`UPDATE facts SET dismissed = 0 WHERE item_id = ?`, id)
	return err
}

// MarkAllRead dismisses every unread shown item of an edition.
func MarkAllRead(d *sql.DB, editionID int64) error {
	now := time.Now().Unix()
	if _, err := d.Exec(`UPDATE facts SET dismissed = 1 WHERE item_id IN (
			SELECT i.id FROM edition_items ei JOIN items i ON i.id = ei.item_id
			WHERE ei.edition_id = ? AND ei.status = 'shown' AND i.opened_at IS NULL AND i.dismissed_at IS NULL)`, editionID); err != nil {
		return err
	}
	_, err := d.Exec(`UPDATE items SET dismissed_at = ? WHERE dismissed_at IS NULL AND opened_at IS NULL AND id IN (
		SELECT item_id FROM edition_items WHERE edition_id = ? AND status = 'shown')`, now, editionID)
	return err
}
