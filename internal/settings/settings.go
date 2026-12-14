// Package settings holds the user-editable configuration stored in the
// database, with defaults for anything not set yet.
package settings

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Settings is the full editable configuration.
type Settings struct {
	Timezone        string // IANA name
	Slots           string // one slot per line: "08:00" or "08:00 mon,tue,wed"
	EditionCap      int
	Layout          string // sections | list
	RetentionDays   int    // editions and their items
	FactsDays       int    // stats facts
	SessionDays     int
	LateBuildHours  int  // build a missed slot at startup if it is at most this old
	FillToCap       bool // fill free slots with items cut only by their source's max
	BalanceSections bool // share each edition between sections by their share
}

// Defaults returns the initial configuration.
func Defaults() Settings {
	return Settings{
		Timezone:       "America/New_York",
		Slots:          "08:00\n16:00",
		EditionCap:     20,
		Layout:         "sections",
		RetentionDays:  7,
		FactsDays:      90,
		SessionDays:    30,
		LateBuildHours: 6,
		FillToCap:      true,
	}
}

// Load reads settings, filling defaults for missing keys.
func Load(d *sql.DB) (Settings, error) {
	s := Defaults()
	rows, err := d.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return s, err
		}
		atoi := func(dst *int) {
			if n, err := strconv.Atoi(v); err == nil {
				*dst = n
			}
		}
		switch k {
		case "timezone":
			s.Timezone = v
		case "slots":
			s.Slots = v
		case "edition_cap":
			atoi(&s.EditionCap)
		case "layout":
			s.Layout = v
		case "retention_days":
			atoi(&s.RetentionDays)
		case "facts_days":
			atoi(&s.FactsDays)
		case "session_days":
			atoi(&s.SessionDays)
		case "late_build_hours":
			atoi(&s.LateBuildHours)
		case "fill_to_cap":
			s.FillToCap = v == "1"
		case "balance_sections":
			s.BalanceSections = v == "1"
		}
	}
	return s, rows.Err()
}

// Validate checks values and returns a user-facing error.
func (s Settings) Validate() error {
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		return fmt.Errorf("unknown timezone %q", s.Timezone)
	}
	if _, err := ParseSlots(s.Slots); err != nil {
		return err
	}
	switch {
	case s.EditionCap < 1 || s.EditionCap > 200:
		return fmt.Errorf("edition cap must be 1–200")
	case s.Layout != "sections" && s.Layout != "list":
		return fmt.Errorf("layout must be sections or list")
	case s.RetentionDays < 1 || s.RetentionDays > 60:
		return fmt.Errorf("retention must be 1–60 days")
	case s.FactsDays < s.RetentionDays || s.FactsDays > 3650:
		return fmt.Errorf("stats retention must be between edition retention and 3650 days")
	case s.SessionDays < 1 || s.SessionDays > 365:
		return fmt.Errorf("session length must be 1–365 days")
	case s.LateBuildHours < 0 || s.LateBuildHours > 24:
		return fmt.Errorf("late build window must be 0–24 hours")
	}
	return nil
}

// Save validates and stores all settings.
func Save(d *sql.DB, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	kv := map[string]string{
		"timezone": s.Timezone, "slots": s.Slots, "edition_cap": strconv.Itoa(s.EditionCap),
		"layout": s.Layout, "retention_days": strconv.Itoa(s.RetentionDays),
		"facts_days": strconv.Itoa(s.FactsDays), "session_days": strconv.Itoa(s.SessionDays),
		"late_build_hours": strconv.Itoa(s.LateBuildHours),
		"fill_to_cap":      map[bool]string{true: "1", false: "0"}[s.FillToCap],
		"balance_sections": map[bool]string{true: "1", false: "0"}[s.BalanceSections],
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	for k, v := range kv {
		if _, err := tx.Exec(`INSERT INTO settings(key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// Location returns the configured time zone (UTC if invalid).
func (s Settings) Location() *time.Location {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// Slot is one scheduled edition time.
type Slot struct {
	Hour, Minute int
	Days         [7]bool // indexed by time.Weekday
}

var dayNames = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

// ParseSlots parses the slots text. Each non-empty line is "HH:MM" (every day)
// or "HH:MM day,day,..." with three-letter day names.
func ParseSlots(text string) ([]Slot, error) {
	var out []Slot
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		var sl Slot
		t, err := time.Parse("15:04", fields[0])
		if err != nil {
			return nil, fmt.Errorf("slot line %d: time must be HH:MM", i+1)
		}
		sl.Hour, sl.Minute = t.Hour(), t.Minute()
		if len(fields) == 1 || fields[1] == "daily" {
			for d := range sl.Days {
				sl.Days[d] = true
			}
		} else {
			for _, name := range strings.Split(strings.ToLower(strings.Join(fields[1:], ",")), ",") {
				name = strings.TrimSpace(name)
				if name == "" {
					continue
				}
				wd, ok := dayNames[name]
				if !ok {
					return nil, fmt.Errorf("slot line %d: unknown day %q (use mon,tue,…)", i+1, name)
				}
				sl.Days[wd] = true
			}
		}
		out = append(out, sl)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one slot is required")
	}
	return out, nil
}

// MostRecent returns the latest slot time at or before now, searching back 8 days.
func MostRecent(slots []Slot, now time.Time, loc *time.Location) (time.Time, bool) {
	now = now.In(loc)
	var best time.Time
	found := false
	for back := 0; back <= 8; back++ {
		day := now.AddDate(0, 0, -back)
		for _, sl := range slots {
			if !sl.Days[day.Weekday()] {
				continue
			}
			t := time.Date(day.Year(), day.Month(), day.Day(), sl.Hour, sl.Minute, 0, 0, loc)
			if !t.After(now) && (!found || t.After(best)) {
				best, found = t, true
			}
		}
		if found {
			return best, true
		}
	}
	return best, found
}

// Next returns the first slot time strictly after now, searching ahead 8 days.
func Next(slots []Slot, now time.Time, loc *time.Location) (time.Time, bool) {
	now = now.In(loc)
	var best time.Time
	found := false
	for ahead := 0; ahead <= 8; ahead++ {
		day := now.AddDate(0, 0, ahead)
		for _, sl := range slots {
			if !sl.Days[day.Weekday()] {
				continue
			}
			t := time.Date(day.Year(), day.Month(), day.Day(), sl.Hour, sl.Minute, 0, 0, loc)
			if t.After(now) && (!found || t.Before(best)) {
				best, found = t, true
			}
		}
		if found {
			return best, true
		}
	}
	return best, found
}

// SlotKey is the unique key of an edition scheduled at t.
func SlotKey(t time.Time) string { return t.Format("2006-01-02T15:04") }
