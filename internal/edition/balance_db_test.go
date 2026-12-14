package edition

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/db"
	"github.com/jacksonbarr1/newsfeed/internal/settings"
)

// End to end: Build reads shares and the balance setting from the database.
func TestBuildBalancedFromDB(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	exec(`INSERT INTO sections(id, name, position, share) VALUES (1, 'Tech', 0, 3), (2, 'Fun', 1, 1)`)
	exec(`INSERT INTO sources(id, name, kind, url, created_at, section_id, mode, max_age_hours) VALUES
		(1, 'tech', 'rss', 'https://t.example/', 0, 1, 'ranked', 48), (2, 'fun', 'rss', 'https://f.example/', 0, 2, 'ranked', 48)`)
	for i := 0; i < 10; i++ {
		for src := 1; src <= 2; src++ {
			exec(`INSERT INTO items(source_id, external_id, canonical_url, url, title, published_at, first_seen_at)
				VALUES (?, ?, '', '', 't', ?, ?)`, src, i, now.Add(-time.Duration(i)*time.Minute).Unix(), now.Add(-time.Hour).Unix())
		}
	}
	st := settings.Defaults()
	st.EditionCap, st.BalanceSections = 8, true
	if err := settings.Save(d, st); err != nil {
		t.Fatal(err)
	}
	st, _ = settings.Load(d)
	eid, err := Build(d, st, now, "regular")
	if err != nil {
		t.Fatal(err)
	}
	counts := map[int64]int{}
	rows, err := d.Query(`SELECT i.source_id, ei.reason FROM edition_items ei JOIN items i ON i.id = ei.item_id
		WHERE ei.edition_id = ? AND ei.status = 'shown'`, eid)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var src int64
		var reason string
		rows.Scan(&src, &reason)
		counts[src]++
		if !strings.Contains(reason, "; section ") {
			t.Errorf("why line lacks section: %q", reason)
		}
	}
	if counts[1] != 6 || counts[2] != 2 {
		t.Fatalf("shares 3:1 of 8 = 6:2, got %v", counts)
	}
}
