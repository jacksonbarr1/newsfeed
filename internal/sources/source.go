// Package sources defines feed sources, their storage and the adapters that fetch them.
package sources

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Source is one configured feed.
type Source struct {
	ID               int64
	Name             string
	Kind             string
	URL              string
	SectionID        sql.NullInt64
	SectionName      string // filled by List
	Mode             string // followed | ranked
	Weight           float64
	MaxPerEdition    int
	MinScore         float64
	FetchIntervalMin int
	MaxAgeHours      int
	TitleInclude     string
	TitleExclude     string
	RequireMatch     bool
	Options          string // JSON
	Enabled          bool
	NextFetchAt      int64
	LastFetchAt      sql.NullInt64
	LastOKAt         sql.NullInt64
	LastNewAt        sql.NullInt64
	LastError        string
	CreatedAt        int64
}

// Option reads a string option from Options JSON.
func (s Source) Option(key string) string {
	var m map[string]any
	if json.Unmarshal([]byte(s.Options), &m) != nil {
		return ""
	}
	if v, ok := m[key]; ok {
		return fmt.Sprint(v)
	}
	return ""
}

// Validate checks a source before saving.
func (s *Source) Validate() error {
	s.Name = strings.TrimSpace(s.Name)
	s.URL = strings.TrimSpace(s.URL)
	if s.Name == "" {
		return fmt.Errorf("name is required")
	}
	ad, ok := Adapters[s.Kind]
	if !ok {
		return fmt.Errorf("unknown source type %q", s.Kind)
	}
	if ad.NeedsURL() && !strings.HasPrefix(s.URL, "http://") && !strings.HasPrefix(s.URL, "https://") {
		return fmt.Errorf("URL must start with http:// or https://")
	}
	if s.Mode != "followed" && s.Mode != "ranked" {
		return fmt.Errorf("mode must be followed or ranked")
	}
	if s.Weight <= 0 || s.Weight > 10 {
		return fmt.Errorf("weight must be between 0 and 10")
	}
	if s.MaxPerEdition < 0 || s.FetchIntervalMin < 10 || s.FetchIntervalMin > 1440 || s.MaxAgeHours < 1 || s.MaxAgeHours > 720 {
		return fmt.Errorf("check numbers: per-edition max ≥ 0, fetch interval 10–1440 min, max age 1–720 h")
	}
	for _, p := range []string{s.TitleInclude, s.TitleExclude} {
		if _, err := CompilePattern(p); err != nil {
			return err
		}
	}
	if strings.TrimSpace(s.Options) == "" {
		s.Options = "{}"
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s.Options), &m); err != nil {
		return fmt.Errorf("options must be a JSON object: %v", err)
	}
	return nil
}

const sourceCols = `s.id, s.name, s.kind, s.url, s.section_id, COALESCE(sec.name, ''), s.mode, s.weight,
	s.max_per_edition, s.min_score, s.fetch_interval_min, s.max_age_hours, s.title_include, s.title_exclude,
	s.require_match, s.options, s.enabled, s.next_fetch_at, s.last_fetch_at, s.last_ok_at, s.last_new_at,
	s.last_error, s.created_at`

func scanSource(sc interface{ Scan(...any) error }) (Source, error) {
	var s Source
	err := sc.Scan(&s.ID, &s.Name, &s.Kind, &s.URL, &s.SectionID, &s.SectionName, &s.Mode, &s.Weight,
		&s.MaxPerEdition, &s.MinScore, &s.FetchIntervalMin, &s.MaxAgeHours, &s.TitleInclude, &s.TitleExclude,
		&s.RequireMatch, &s.Options, &s.Enabled, &s.NextFetchAt, &s.LastFetchAt, &s.LastOKAt, &s.LastNewAt,
		&s.LastError, &s.CreatedAt)
	return s, err
}

// List returns all sources ordered by section then name.
func List(d *sql.DB) ([]Source, error) {
	rows, err := d.Query(`SELECT ` + sourceCols + ` FROM sources s LEFT JOIN sections sec ON sec.id = s.section_id
		ORDER BY COALESCE(sec.position, 9999), s.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Source
	for rows.Next() {
		s, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Get returns one source.
func Get(d *sql.DB, id int64) (Source, error) {
	return scanSource(d.QueryRow(`SELECT `+sourceCols+` FROM sources s LEFT JOIN sections sec ON sec.id = s.section_id
		WHERE s.id = ?`, id))
}

// Save inserts (ID == 0) or updates a source. Changing it schedules an immediate fetch.
func Save(d *sql.DB, s *Source) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if s.ID == 0 {
		res, err := d.Exec(`INSERT INTO sources (name, kind, url, section_id, mode, weight, max_per_edition, min_score,
			fetch_interval_min, max_age_hours, title_include, title_exclude, require_match, options, enabled, next_fetch_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
			s.Name, s.Kind, s.URL, s.SectionID, s.Mode, s.Weight, s.MaxPerEdition, s.MinScore, s.FetchIntervalMin,
			s.MaxAgeHours, s.TitleInclude, s.TitleExclude, s.RequireMatch, s.Options, s.Enabled, time.Now().Unix())
		if err != nil {
			return err
		}
		s.ID, _ = res.LastInsertId()
		return nil
	}
	_, err := d.Exec(`UPDATE sources SET name=?, kind=?, url=?, section_id=?, mode=?, weight=?, max_per_edition=?,
		min_score=?, fetch_interval_min=?, max_age_hours=?, title_include=?, title_exclude=?, require_match=?,
		options=?, enabled=?, next_fetch_at=0 WHERE id=?`,
		s.Name, s.Kind, s.URL, s.SectionID, s.Mode, s.Weight, s.MaxPerEdition, s.MinScore, s.FetchIntervalMin,
		s.MaxAgeHours, s.TitleInclude, s.TitleExclude, s.RequireMatch, s.Options, s.Enabled, s.ID)
	return err
}

// Delete removes a source and (by cascade) its items.
func Delete(d *sql.DB, id int64) error {
	_, err := d.Exec(`DELETE FROM sources WHERE id = ?`, id)
	return err
}

// Section is a newspaper-style group of sources.
type Section struct {
	ID       int64
	Name     string
	Position int
	Share    float64 // relative share of an edition when balancing; 0 = only leftovers
	Sources  int     // number of sources assigned (filled by ListSections)
}

// ListSections returns sections in display order.
func ListSections(d *sql.DB) ([]Section, error) {
	rows, err := d.Query(`SELECT s.id, s.name, s.position, s.share,
		(SELECT COUNT(*) FROM sources WHERE section_id = s.id) FROM sections s ORDER BY s.position, s.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Section
	for rows.Next() {
		var s Section
		if err := rows.Scan(&s.ID, &s.Name, &s.Position, &s.Share, &s.Sources); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SaveSectionTable replaces the section list from the settings table. Rows keep their
// ID, so renaming a section keeps its sources; rows with ID 0 are new; existing
// sections missing from rows are deleted (their sources become unsectioned).
func SaveSectionTable(d *sql.DB, rows []Section) error {
	seen := map[string]bool{}
	for _, r := range rows {
		n := strings.ToLower(strings.TrimSpace(r.Name))
		if n == "" {
			return fmt.Errorf("section name missing")
		}
		if seen[n] {
			return fmt.Errorf("section %q appears twice", strings.TrimSpace(r.Name))
		}
		seen[n] = true
		if r.Share < 0 || r.Share > 100 {
			return fmt.Errorf("share for %q must be 0–100", strings.TrimSpace(r.Name))
		}
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keep := map[int64]bool{}
	for _, r := range rows {
		if r.ID > 0 {
			keep[r.ID] = true
		}
	}
	existing, err := tx.Query(`SELECT id FROM sections`)
	if err != nil {
		return err
	}
	var drop []int64
	for existing.Next() {
		var id int64
		existing.Scan(&id)
		if !keep[id] {
			drop = append(drop, id)
		}
	}
	existing.Close()
	for _, id := range drop {
		if _, err := tx.Exec(`DELETE FROM sections WHERE id = ?`, id); err != nil {
			return err
		}
	}
	// Two phases so names can be swapped or reused without tripping UNIQUE(name).
	for id := range keep {
		if _, err := tx.Exec(`UPDATE sections SET name = '\x00' || id WHERE id = ?`, id); err != nil {
			return err
		}
	}
	for i, r := range rows {
		name := strings.TrimSpace(r.Name)
		if r.ID > 0 {
			res, err := tx.Exec(`UPDATE sections SET name = ?, position = ?, share = ? WHERE id = ?`, name, i, r.Share, r.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				continue
			}
		}
		if _, err := tx.Exec(`INSERT INTO sections(name, position, share) VALUES (?, ?, ?)`, name, i, r.Share); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetSectionShare sets the share of the section with this name (case-insensitive), if it exists.
func SetSectionShare(d *sql.DB, name string, share float64) error {
	if share < 0 || share > 100 {
		return fmt.Errorf("share for %q must be 0–100", name)
	}
	_, err := d.Exec(`UPDATE sections SET share = ? WHERE lower(name) = lower(?)`, share, strings.TrimSpace(name))
	return err
}

// SaveSections replaces the section list from an ordered list of names,
// keeping IDs (and source assignments) of names that already exist.
func SaveSections(d *sql.DB, names []string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keep := map[string]bool{}
	for i, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || keep[strings.ToLower(n)] {
			continue
		}
		keep[strings.ToLower(n)] = true
		if _, err := tx.Exec(`INSERT INTO sections(name, position) VALUES (?, ?)
			ON CONFLICT(name) DO UPDATE SET position = excluded.position`, n, i); err != nil {
			return err
		}
	}
	rows, err := tx.Query(`SELECT id, name FROM sections`)
	if err != nil {
		return err
	}
	var drop []int64
	for rows.Next() {
		var id int64
		var n string
		rows.Scan(&id, &n)
		if !keep[strings.ToLower(n)] {
			drop = append(drop, id)
		}
	}
	rows.Close()
	for _, id := range drop {
		if _, err := tx.Exec(`DELETE FROM sections WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Rule boosts or mutes items whose title (or summary) matches a pattern.
type Rule struct {
	ID         int64
	SourceID   sql.NullInt64
	SourceName string
	Kind       string // boost | mute
	Pattern    string
	Weight     float64
}

// ListRules returns all rules.
func ListRules(d *sql.DB) ([]Rule, error) {
	rows, err := d.Query(`SELECT r.id, r.source_id, COALESCE(s.name, ''), r.kind, r.pattern, r.weight
		FROM rules r LEFT JOIN sources s ON s.id = r.source_id ORDER BY r.kind, COALESCE(s.name, ''), r.pattern`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.SourceID, &r.SourceName, &r.Kind, &r.Pattern, &r.Weight); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddRule validates and stores a rule.
func AddRule(d *sql.DB, r Rule) error {
	r.Pattern = strings.TrimSpace(r.Pattern)
	if r.Pattern == "" {
		return fmt.Errorf("pattern is required")
	}
	if _, err := CompilePattern(r.Pattern); err != nil {
		return err
	}
	if r.Kind != "boost" && r.Kind != "mute" {
		return fmt.Errorf("kind must be boost or mute")
	}
	if r.Kind == "boost" && (r.Weight <= 0 || r.Weight > 5) {
		return fmt.Errorf("boost weight must be between 0 and 5")
	}
	_, err := d.Exec(`INSERT INTO rules(source_id, kind, pattern, weight) VALUES (?, ?, ?, ?)`,
		r.SourceID, r.Kind, r.Pattern, r.Weight)
	return err
}

// DeleteRule removes a rule.
func DeleteRule(d *sql.DB, id int64) error {
	_, err := d.Exec(`DELETE FROM rules WHERE id = ?`, id)
	return err
}
