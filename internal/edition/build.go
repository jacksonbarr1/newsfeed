// Package edition builds frozen, capped editions from the item pool and reads them back.
package edition

import (
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/settings"
	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

// Candidate is a pool item considered for an edition.
type Candidate struct {
	ItemID    int64
	SourceID  int64
	Title     string
	Summary   string
	Published int64
	Score     sql.NullFloat64
	Rank      float64
	Followed  bool
	Reason    string
}

// Build creates the edition for scheduledAt. It is a no-op if it already exists.
func Build(d *sql.DB, st settings.Settings, scheduledAt time.Time, kind string) (int64, error) {
	key := settings.SlotKey(scheduledAt.In(st.Location()))
	var existing int64
	if err := d.QueryRow(`SELECT id FROM editions WHERE slot_key=?`, key).Scan(&existing); err == nil {
		return existing, nil
	}
	now := time.Now()

	srcList, err := sources.List(d)
	if err != nil {
		return 0, err
	}
	srcs := map[int64]sources.Source{}
	for _, s := range srcList {
		srcs[s.ID] = s
	}
	rules, err := sources.ListRules(d)
	if err != nil {
		return 0, err
	}
	cands, err := loadCandidates(d, now)
	if err != nil {
		return 0, err
	}
	dists, err := scoreDistributions(d, now)
	if err != nil {
		return 0, err
	}
	scored := Score(cands, srcs, rules, dists, now)
	shown, cut := Select(scored, srcs, st.EditionCap, st.FillToCap)

	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO editions(slot_key, kind, scheduled_at, built_at) VALUES (?, ?, ?, ?)`,
		key, kind, scheduledAt.Unix(), now.Unix())
	if err != nil {
		return 0, err
	}
	eid, _ := res.LastInsertId()
	write := func(list []Candidate, status string) error {
		for i, c := range list {
			if _, err := tx.Exec(`INSERT INTO edition_items(edition_id, item_id, status, position, rank_score, reason)
				VALUES (?, ?, ?, ?, ?, ?)`, eid, c.ItemID, status, i, c.Rank, c.Reason); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE items SET consumed_at=? WHERE id=?`, now.Unix(), c.ItemID); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO facts(item_id, source_id, source_name, edition_at, status, rank_score)
				VALUES (?, ?, ?, ?, ?, ?)`, c.ItemID, c.SourceID, srcs[c.SourceID].Name, scheduledAt.Unix(), status, c.Rank); err != nil {
				return err
			}
		}
		return nil
	}
	if err := write(shown, "shown"); err != nil {
		return 0, err
	}
	if err := write(cut, "cut"); err != nil {
		return 0, err
	}
	return eid, tx.Commit()
}

func loadCandidates(d *sql.DB, now time.Time) ([]Candidate, error) {
	rows, err := d.Query(`SELECT i.id, i.source_id, i.title, i.summary, i.published_at, i.score
		FROM items i JOIN sources s ON s.id = i.source_id
		WHERE s.enabled = 1 AND i.consumed_at IS NULL AND i.dup_of IS NULL
		  AND i.published_at >= ? - s.max_age_hours * 3600 AND i.first_seen_at <= ?`, now.Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.ItemID, &c.SourceID, &c.Title, &c.Summary, &c.Published, &c.Score); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// scoreDistributions returns each scored source's scores from the last 7 days, sorted.
func scoreDistributions(d *sql.DB, now time.Time) (map[int64][]float64, error) {
	rows, err := d.Query(`SELECT source_id, score FROM items WHERE score IS NOT NULL AND first_seen_at >= ?`,
		now.Add(-7*24*time.Hour).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]float64{}
	for rows.Next() {
		var id int64
		var sc float64
		if err := rows.Scan(&id, &sc); err != nil {
			return nil, err
		}
		out[id] = append(out[id], sc)
	}
	for _, v := range out {
		sort.Float64s(v)
	}
	return out, rows.Err()
}

func percentile(sorted []float64, x float64) float64 {
	if len(sorted) == 0 {
		return 0.5
	}
	lo := sort.SearchFloat64s(sorted, x)
	hi := sort.Search(len(sorted), func(i int) bool { return sorted[i] > x })
	return (float64(lo) + 0.5*float64(hi-lo)) / float64(len(sorted))
}

// Score applies filters and rules and computes rank scores. Filtered items are dropped
// (they stay in the pool and may qualify later, e.g. once their score rises).
func Score(cands []Candidate, srcs map[int64]sources.Source, rules []sources.Rule, dists map[int64][]float64, now time.Time) []Candidate {
	var out []Candidate
	for _, c := range cands {
		s, ok := srcs[c.SourceID]
		if !ok {
			continue
		}
		inc, _ := sources.CompilePattern(s.TitleInclude)
		exc, _ := sources.CompilePattern(s.TitleExclude)
		if !inc.Empty() && !inc.Match(c.Title) {
			continue
		}
		if exc.Match(c.Title) {
			continue
		}
		if c.Score.Valid && c.Score.Float64 < s.MinScore {
			continue
		}
		text := c.Title + "\n" + c.Summary
		muted, boost := false, 0.0
		var matched []string
		for _, r := range rules {
			if r.SourceID.Valid && r.SourceID.Int64 != s.ID {
				continue
			}
			p, err := sources.CompilePattern(r.Pattern)
			if err != nil || !p.Match(text) {
				continue
			}
			if r.Kind == "mute" {
				muted = true
				break
			}
			boost += r.Weight
			matched = append(matched, r.Pattern)
		}
		if muted || (s.RequireMatch && boost == 0) {
			continue
		}
		var base float64
		var basis string
		if c.Score.Valid {
			base = percentile(dists[s.ID], c.Score.Float64)
			basis = fmt.Sprintf("score %.0f = p%.0f within %s", c.Score.Float64, base*100, s.Name)
		} else {
			age := now.Sub(time.Unix(c.Published, 0)).Hours()
			base = 1 - age/float64(s.MaxAgeHours)
			if base < 0 {
				base = 0
			}
			if base > 1 {
				base = 1
			}
			basis = fmt.Sprintf("recency %.2f", base)
		}
		c.Rank = s.Weight * (base + boost)
		c.Followed = s.Mode == "followed"
		c.Reason = fmt.Sprintf("%s; weight %.2g", basis, s.Weight)
		if boost > 0 {
			c.Reason += fmt.Sprintf("; boost +%.2g (%v)", boost, matched)
		}
		if c.Followed {
			c.Reason = "followed source; " + c.Reason
		}
		out = append(out, c)
	}
	return out
}

// Select fills the edition: followed sources first (newest first), then ranked
// items by rank, honouring per-source maxima and the edition cap. With fill, slots
// still free after that go to the best-ranked items that were cut only because
// their source had reached its max.
func Select(cands []Candidate, srcs map[int64]sources.Source, cap int, fill bool) (shown, cut []Candidate) {
	var followed, ranked []Candidate
	for _, c := range cands {
		if c.Followed {
			followed = append(followed, c)
		} else {
			ranked = append(ranked, c)
		}
	}
	sort.SliceStable(followed, func(i, j int) bool { return followed[i].Published > followed[j].Published })
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].Rank > ranked[j].Rank })
	perSource := map[int64]int{}
	var overMax []Candidate // cut only by their source's max; fill candidates
	place := func(c Candidate) {
		max := srcs[c.SourceID].MaxPerEdition
		switch {
		case max > 0 && perSource[c.SourceID] >= max:
			overMax = append(overMax, c)
		case len(shown) >= cap:
			c.Reason += "; cut: edition cap reached"
			cut = append(cut, c)
		default:
			perSource[c.SourceID]++
			shown = append(shown, c)
		}
	}
	for _, c := range followed {
		place(c)
	}
	for _, c := range ranked {
		place(c)
	}
	if fill {
		sort.SliceStable(overMax, func(i, j int) bool { return overMax[i].Rank > overMax[j].Rank })
	}
	for _, c := range overMax {
		if fill && len(shown) < cap {
			c.Reason += "; filled past source max"
			shown = append(shown, c)
			continue
		}
		c.Reason += "; cut: source max reached"
		cut = append(cut, c)
	}
	return shown, cut
}

// Purge removes expired editions, items, facts and auth leftovers.
func Purge(d *sql.DB, st settings.Settings) error {
	now := time.Now()
	editionCutoff := now.AddDate(0, 0, -st.RetentionDays).Unix()
	stmts := []struct {
		q    string
		args []any
	}{
		{`DELETE FROM editions WHERE scheduled_at < ?`, []any{editionCutoff}},
		// Keep items while their feed could still return them (max age), so they are never re-added as new.
		{`DELETE FROM items WHERE first_seen_at < ? AND id NOT IN (SELECT item_id FROM edition_items)
			AND published_at < ? - (SELECT max_age_hours FROM sources WHERE sources.id = items.source_id) * 3600`,
			[]any{editionCutoff, now.Unix()}},
		{`DELETE FROM facts WHERE edition_at < ?`, []any{now.AddDate(0, 0, -st.FactsDays).Unix()}},
		{`DELETE FROM sessions WHERE expires_at < ?`, []any{now.Unix()}},
		{`DELETE FROM enroll_tokens WHERE expires_at < ?`, []any{now.Unix()}},
	}
	for _, s := range stmts {
		if _, err := d.Exec(s.q, s.args...); err != nil {
			return err
		}
	}
	return nil
}
