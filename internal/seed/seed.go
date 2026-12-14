// Package seed exports and imports configuration (sections, sources, rules,
// settings) as JSON. Personal sources live in an import file, never in the repo.
package seed

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jacksonbarr1/newsfeed/internal/settings"
	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

// File is the import/export format.
type File struct {
	Version  int           `json:"version"`
	Settings *SettingsJSON `json:"settings,omitempty"`
	Sections []string      `json:"sections"`
	// SectionShares maps section name to its share (balancing). Absent sections keep theirs.
	SectionShares map[string]float64 `json:"section_shares,omitempty"`
	Sources       []SourceJSON       `json:"sources"`
	Rules         []RuleJSON         `json:"rules"`
}

// SettingsJSON mirrors settings.Settings.
type SettingsJSON struct {
	Timezone        string `json:"timezone"`
	Slots           string `json:"slots"`
	EditionCap      int    `json:"edition_cap"`
	Layout          string `json:"layout"`
	RetentionDays   int    `json:"retention_days"`
	FactsDays       int    `json:"facts_days"`
	SessionDays     int    `json:"session_days"`
	LateBuildHours  int    `json:"late_build_hours"`
	FillToCap       *bool  `json:"fill_to_cap,omitempty"`      // absent in older files: keep the default (on)
	BalanceSections *bool  `json:"balance_sections,omitempty"` // absent in older files: keep the current value
}

// SourceJSON is one source; Section refers to a section by name.
type SourceJSON struct {
	Name             string          `json:"name"`
	Kind             string          `json:"kind"`
	URL              string          `json:"url,omitempty"`
	Section          string          `json:"section,omitempty"`
	Mode             string          `json:"mode"`
	Weight           float64         `json:"weight"`
	MaxPerEdition    int             `json:"max_per_edition"`
	MinScore         float64         `json:"min_score,omitempty"`
	FetchIntervalMin int             `json:"fetch_interval_min,omitempty"`
	MaxAgeHours      int             `json:"max_age_hours,omitempty"`
	TitleInclude     string          `json:"title_include,omitempty"`
	TitleExclude     string          `json:"title_exclude,omitempty"`
	RequireMatch     bool            `json:"require_match,omitempty"`
	Options          json.RawMessage `json:"options,omitempty"`
	Enabled          *bool           `json:"enabled,omitempty"`
}

// RuleJSON is one rule; Source empty means all sources.
type RuleJSON struct {
	Source  string  `json:"source,omitempty"`
	Kind    string  `json:"kind"`
	Pattern string  `json:"pattern"`
	Weight  float64 `json:"weight,omitempty"`
}

// Export returns the current configuration.
func Export(d *sql.DB) (File, error) {
	f := File{Version: 1}
	st, err := settings.Load(d)
	if err != nil {
		return f, err
	}
	fill, balance := st.FillToCap, st.BalanceSections
	f.Settings = &SettingsJSON{st.Timezone, st.Slots, st.EditionCap, st.Layout, st.RetentionDays, st.FactsDays, st.SessionDays, st.LateBuildHours, &fill, &balance}
	secs, err := sources.ListSections(d)
	if err != nil {
		return f, err
	}
	f.SectionShares = map[string]float64{}
	for _, s := range secs {
		f.Sections = append(f.Sections, s.Name)
		f.SectionShares[s.Name] = s.Share
	}
	srcs, err := sources.List(d)
	if err != nil {
		return f, err
	}
	for _, s := range srcs {
		en := s.Enabled
		f.Sources = append(f.Sources, SourceJSON{
			Name: s.Name, Kind: s.Kind, URL: s.URL, Section: s.SectionName, Mode: s.Mode, Weight: s.Weight,
			MaxPerEdition: s.MaxPerEdition, MinScore: s.MinScore, FetchIntervalMin: s.FetchIntervalMin,
			MaxAgeHours: s.MaxAgeHours, TitleInclude: s.TitleInclude, TitleExclude: s.TitleExclude,
			RequireMatch: s.RequireMatch, Options: json.RawMessage(s.Options), Enabled: &en,
		})
	}
	rules, err := sources.ListRules(d)
	if err != nil {
		return f, err
	}
	for _, r := range rules {
		f.Rules = append(f.Rules, RuleJSON{Source: r.SourceName, Kind: r.Kind, Pattern: r.Pattern, Weight: r.Weight})
	}
	return f, nil
}

// Import merges f into the database: sections are added (existing order kept,
// new ones appended), sources are matched by name and updated or created,
// rules are added unless an identical one exists. Returns a summary.
func Import(d *sql.DB, f File) (string, error) {
	if f.Version != 1 {
		return "", fmt.Errorf("unsupported file version %d", f.Version)
	}
	if f.Settings != nil {
		s := f.Settings
		cur, err := settings.Load(d)
		if err != nil {
			return "", err
		}
		balance := cur.BalanceSections
		if s.BalanceSections != nil {
			balance = *s.BalanceSections
		}
		if err := settings.Save(d, settings.Settings{Timezone: s.Timezone, Slots: s.Slots, EditionCap: s.EditionCap,
			Layout: s.Layout, RetentionDays: s.RetentionDays, FactsDays: s.FactsDays, SessionDays: s.SessionDays,
			LateBuildHours: s.LateBuildHours, FillToCap: s.FillToCap == nil || *s.FillToCap, BalanceSections: balance}); err != nil {
			return "", fmt.Errorf("settings: %w", err)
		}
	}
	secs, err := sources.ListSections(d)
	if err != nil {
		return "", err
	}
	var names []string
	have := map[string]bool{}
	for _, s := range secs {
		names = append(names, s.Name)
		have[strings.ToLower(s.Name)] = true
	}
	for _, n := range f.Sections {
		if !have[strings.ToLower(n)] {
			names = append(names, n)
			have[strings.ToLower(n)] = true
		}
	}
	for _, s := range f.Sources {
		if s.Section != "" && !have[strings.ToLower(s.Section)] {
			names = append(names, s.Section)
			have[strings.ToLower(s.Section)] = true
		}
	}
	if err := sources.SaveSections(d, names); err != nil {
		return "", err
	}
	for name, share := range f.SectionShares {
		if err := sources.SetSectionShare(d, name, share); err != nil {
			return "", err
		}
	}
	secs, _ = sources.ListSections(d)
	secID := map[string]int64{}
	for _, s := range secs {
		secID[strings.ToLower(s.Name)] = s.ID
	}
	existing, err := sources.List(d)
	if err != nil {
		return "", err
	}
	byName := map[string]sources.Source{}
	for _, s := range existing {
		byName[strings.ToLower(s.Name)] = s
	}
	created, updated := 0, 0
	for _, sj := range f.Sources {
		s := byName[strings.ToLower(sj.Name)]
		isNew := s.ID == 0
		s.Name, s.Kind, s.URL, s.Mode, s.Weight = sj.Name, sj.Kind, sj.URL, sj.Mode, sj.Weight
		s.MaxPerEdition, s.MinScore = sj.MaxPerEdition, sj.MinScore
		s.FetchIntervalMin, s.MaxAgeHours = def(sj.FetchIntervalMin, 60), def(sj.MaxAgeHours, 48)
		s.TitleInclude, s.TitleExclude, s.RequireMatch = sj.TitleInclude, sj.TitleExclude, sj.RequireMatch
		if s.Mode == "" {
			s.Mode = "followed"
		}
		if s.Weight == 0 {
			s.Weight = 1
		}
		s.Options = "{}"
		if len(sj.Options) > 0 {
			s.Options = string(sj.Options)
		}
		s.Enabled = sj.Enabled == nil || *sj.Enabled
		s.SectionID = sql.NullInt64{}
		if id, ok := secID[strings.ToLower(sj.Section)]; ok {
			s.SectionID = sql.NullInt64{Int64: id, Valid: true}
		}
		if err := sources.Save(d, &s); err != nil {
			return "", fmt.Errorf("source %q: %w", sj.Name, err)
		}
		byName[strings.ToLower(s.Name)] = s
		if isNew {
			created++
		} else {
			updated++
		}
	}
	rules, err := sources.ListRules(d)
	if err != nil {
		return "", err
	}
	seen := map[string]bool{}
	for _, r := range rules {
		seen[strings.ToLower(r.SourceName+"\x00"+r.Kind+"\x00"+r.Pattern)] = true
	}
	added := 0
	for _, rj := range f.Rules {
		k := strings.ToLower(rj.Source + "\x00" + rj.Kind + "\x00" + rj.Pattern)
		if seen[k] {
			continue
		}
		r := sources.Rule{Kind: rj.Kind, Pattern: rj.Pattern, Weight: rj.Weight}
		if r.Kind == "boost" && r.Weight == 0 {
			r.Weight = 0.5
		}
		if rj.Source != "" {
			s, ok := byName[strings.ToLower(rj.Source)]
			if !ok {
				return "", fmt.Errorf("rule %q refers to unknown source %q", rj.Pattern, rj.Source)
			}
			r.SourceID = sql.NullInt64{Int64: s.ID, Valid: true}
		}
		if err := sources.AddRule(d, r); err != nil {
			return "", fmt.Errorf("rule %q: %w", rj.Pattern, err)
		}
		seen[k] = true
		added++
	}
	return fmt.Sprintf("%d sources created, %d updated, %d rules added", created, updated, added), nil
}

func def(v, d int) int {
	if v == 0 {
		return d
	}
	return v
}
