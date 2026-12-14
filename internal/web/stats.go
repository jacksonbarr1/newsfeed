package web

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/edition"
	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

// Per-source statistics. Two data sources with different lifetimes:
//   - facts (kept "keep stats" days, default 90): every item that reached an edition,
//     shown or cut, and whether it was later opened or marked read without opening.
//   - items (kept about a week): everything fetched, including duplicates and items
//     that never reached an edition (too old, below min score, muted, still waiting).

// statWindows are the selectable windows (days); longer ones are capped by facts retention.
var statWindows = []int{7, 30, 90}

// Tally counts what reached editions in a window.
type Tally struct {
	Offered   int // reached an edition (shown + cut)
	Shown     int
	Cut       int
	Opened    int // shown and opened
	Dismissed int // shown and marked read without opening
}

// Ignored is shown items neither opened nor marked read (includes the current, unread edition).
func (t Tally) Ignored() int { return t.Shown - t.Opened - t.Dismissed }

// SourceStat is one row of the overview, or the header of the detail page.
type SourceStat struct {
	Source sources.Source
	Tally
	Editions   int     // editions in the window (shared by all sources)
	Days       float64 // days the window really covers (at least 1)
	Fetched7   int     // items first seen in the last 7 days
	Dupes7     int     // of those, duplicates of another source's item
	FetchDays7 float64 // days the 7-day fetch window really covers (at least 1)
}

func perDay(n int, days float64) float64 {
	if days <= 0 {
		return 0
	}
	return float64(n) / days
}

func (s SourceStat) OfferedPerDay() float64     { return perDay(s.Offered, s.Days) }
func (s SourceStat) ShownPerDay() float64       { return perDay(s.Shown, s.Days) }
func (s SourceStat) FetchedPerDay() float64     { return perDay(s.Fetched7, s.FetchDays7) }
func (s SourceStat) OfferedPerEdition() float64 { return perDay(s.Offered, float64(s.Editions)) }
func (s SourceStat) ShownPerEdition() float64   { return perDay(s.Shown, float64(s.Editions)) }

// Pct is a/b as a whole percentage, or -1 when b is 0 (rendered as "–").
func Pct(a, b int) int {
	if b == 0 {
		return -1
	}
	return int(float64(a)*100/float64(b) + 0.5)
}

func (s SourceStat) CutPct() int     { return Pct(s.Cut, s.Offered) }
func (s SourceStat) OpenPct() int    { return Pct(s.Opened, s.Shown) }
func (s SourceStat) DismissPct() int { return Pct(s.Dismissed, s.Shown) }
func (s SourceStat) IgnorePct() int  { return Pct(s.Ignored(), s.Shown) }

// coverage returns how many editions and days a window starting at from really covers:
// a new install has less history than the window.
func coverage(d *sql.DB, from, now int64) (editions int, days float64, err error) {
	var first sql.NullInt64
	if err = d.QueryRow(`SELECT COUNT(DISTINCT edition_at), MIN(edition_at) FROM facts WHERE edition_at >= ?`, from).
		Scan(&editions, &first); err != nil {
		return
	}
	days = 1
	if first.Valid {
		if span := float64(now-first.Int64) / 86400; span > 1 {
			days = span
		}
	}
	return
}

const tallyCols = `COUNT(*), SUM(status = 'shown'), SUM(status = 'cut'),
	SUM(status = 'shown' AND opened = 1), SUM(status = 'shown' AND opened = 0 AND dismissed = 1)`

// sourceStats returns one row per current source for a window of days ending at now.
func sourceStats(d *sql.DB, now time.Time, days int) ([]SourceStat, error) {
	list, err := sources.List(d)
	if err != nil {
		return nil, err
	}
	from := now.AddDate(0, 0, -days).Unix()
	editions, span, err := coverage(d, from, now.Unix())
	if err != nil {
		return nil, err
	}
	tallies := map[int64]Tally{}
	rows, err := d.Query(`SELECT source_id, `+tallyCols+` FROM facts
		WHERE edition_at >= ? AND source_id IS NOT NULL GROUP BY source_id`, from)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var t Tally
		var shown, cut, opened, dismissed sql.NullInt64
		if err := rows.Scan(&id, &t.Offered, &shown, &cut, &opened, &dismissed); err != nil {
			rows.Close()
			return nil, err
		}
		t.Shown, t.Cut, t.Opened, t.Dismissed = int(shown.Int64), int(cut.Int64), int(opened.Int64), int(dismissed.Int64)
		tallies[id] = t
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	from7 := now.AddDate(0, 0, -7).Unix()
	fetchDays := 1.0
	var firstSeen sql.NullInt64
	if err := d.QueryRow(`SELECT MIN(first_seen_at) FROM items WHERE first_seen_at >= ?`, from7).Scan(&firstSeen); err != nil {
		return nil, err
	}
	if firstSeen.Valid {
		if span := float64(now.Unix()-firstSeen.Int64) / 86400; span > 1 {
			fetchDays = span
		}
	}
	type fd struct{ n, dupes int }
	fetched := map[int64]fd{}
	rows, err = d.Query(`SELECT source_id, COUNT(*), SUM(dup_of IS NOT NULL) FROM items
		WHERE first_seen_at >= ? GROUP BY source_id`, from7)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var v fd
		if err := rows.Scan(&id, &v.n, &v.dupes); err != nil {
			rows.Close()
			return nil, err
		}
		fetched[id] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]SourceStat, 0, len(list))
	for _, s := range list {
		f := fetched[s.ID]
		out = append(out, SourceStat{Source: s, Tally: tallies[s.ID], Editions: editions, Days: span,
			Fetched7: f.n, Dupes7: f.dupes, FetchDays7: fetchDays})
	}
	return out, nil
}

// SectionStat is one row of the per-section table: how a section fared per edition.
type SectionStat struct {
	Name     string
	Share    float64
	Target   int     // slots in a full edition with the current shares and cap
	Shown    float64 // average shown per edition
	Offered  float64 // average offered (shown + cut) per edition
	Starved  int     // % of editions where fewer items were offered than its target (-1 = no target)
	Editions int
}

// sectionStats summarises editions since from by section (current source → section mapping;
// sources without a section, or deleted ones, count as "Other").
func sectionStats(d *sql.DB, from int64, secs []sources.Section, cap int) ([]SectionStat, error) {
	shares := make([]float64, len(secs))
	other := -1
	for i, s := range secs {
		shares[i] = s.Share
		if strings.EqualFold(s.Name, "Other") {
			other = i
		}
	}
	targets := edition.Targets(shares, cap)
	idx := map[int64]int{}
	for i, s := range secs {
		idx[s.ID] = i
	}
	out := make([]SectionStat, len(secs))
	for i, s := range secs {
		out[i] = SectionStat{Name: s.Name, Share: s.Share, Target: targets[i]}
	}
	if other < 0 {
		out = append(out, SectionStat{Name: "Other", Share: 1})
		other = len(out) - 1
	}
	rows, err := d.Query(`SELECT f.edition_at, s.section_id, COUNT(*), SUM(f.status = 'shown')
		FROM facts f LEFT JOIN sources s ON s.id = f.source_id
		WHERE f.edition_at >= ? GROUP BY f.edition_at, s.section_id`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type cell struct{ offered, shown int }
	per := map[int64]map[int]*cell{} // edition -> section index -> counts
	for rows.Next() {
		var at int64
		var sec sql.NullInt64
		var offered, shown int
		if err := rows.Scan(&at, &sec, &offered, &shown); err != nil {
			return nil, err
		}
		i := other
		if sec.Valid {
			if j, ok := idx[sec.Int64]; ok {
				i = j
			}
		}
		if per[at] == nil {
			per[at] = map[int]*cell{}
		}
		if per[at][i] == nil {
			per[at][i] = &cell{}
		}
		per[at][i].offered += offered
		per[at][i].shown += shown
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	n := len(per)
	for i := range out {
		out[i].Editions = n
		out[i].Starved = -1
		if n == 0 {
			continue
		}
		var off, sh, starved int
		for _, m := range per {
			c := m[i]
			if c == nil {
				c = &cell{}
			}
			off += c.offered
			sh += c.shown
			if out[i].Target > 0 && c.offered < out[i].Target {
				starved++
			}
		}
		out[i].Offered, out[i].Shown = float64(off)/float64(n), float64(sh)/float64(n)
		if out[i].Target > 0 {
			out[i].Starved = Pct(starved, n)
		}
	}
	return out, nil
}

// DayRow is one local day of a source's history.
type DayRow struct {
	Day string // e.g. "Sun 13 Dec"
	Tally
}

// CutReasons counts why this source's items in retained editions were cut or filled.
type CutReasons struct {
	SourceMax, EditionCap, Filled int
}

// sourceDays returns the last n local days for one source, newest first (days with nothing included).
func sourceDays(d *sql.DB, id int64, now time.Time, loc *time.Location, n int) ([]DayRow, error) {
	local := now.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -(n - 1))
	rows, err := d.Query(`SELECT edition_at, status, opened, dismissed FROM facts WHERE source_id = ? AND edition_at >= ?`,
		id, start.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byDay := map[string]*Tally{}
	for rows.Next() {
		var at int64
		var status string
		var opened, dismissed bool
		if err := rows.Scan(&at, &status, &opened, &dismissed); err != nil {
			return nil, err
		}
		k := time.Unix(at, 0).In(loc).Format("2006-01-02")
		t := byDay[k]
		if t == nil {
			t = &Tally{}
			byDay[k] = t
		}
		t.Offered++
		if status == "cut" {
			t.Cut++
			continue
		}
		t.Shown++
		switch {
		case opened:
			t.Opened++
		case dismissed:
			t.Dismissed++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]DayRow, 0, n)
	for i := n - 1; i >= 0; i-- {
		day := start.AddDate(0, 0, i)
		r := DayRow{Day: day.Format("Mon 2 Jan")}
		if t := byDay[day.Format("2006-01-02")]; t != nil {
			r.Tally = *t
		}
		out = append(out, r)
	}
	return out, nil
}

func sourceCutReasons(d *sql.DB, id int64) (CutReasons, error) {
	var c CutReasons
	var a, b, f sql.NullInt64
	err := d.QueryRow(`SELECT SUM(ei.reason LIKE '%cut: source max reached'), SUM(ei.reason LIKE '%cut: edition cap reached'),
			SUM(ei.reason LIKE '%filled past source max')
		FROM edition_items ei JOIN items i ON i.id = ei.item_id WHERE i.source_id = ?`, id).Scan(&a, &b, &f)
	c.SourceMax, c.EditionCap, c.Filled = int(a.Int64), int(b.Int64), int(f.Int64)
	return c, err
}

func statWindow(r *http.Request, factsDays int) int {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	ws := windowsFor(factsDays)
	for _, w := range ws {
		if w == days {
			return days
		}
	}
	if len(ws) > 1 {
		return ws[1] // 30 days
	}
	return ws[0]
}

func (s *Server) adminStats(w http.ResponseWriter, r *http.Request) {
	st := s.settings()
	days := statWindow(r, st.FactsDays)
	list, err := sourceStats(s.DB, time.Now(), days)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sortBy := r.URL.Query().Get("sort")
	key := map[string]func(SourceStat) float64{
		"offered": SourceStat.OfferedPerDay, "shown": SourceStat.ShownPerDay, "fetched": SourceStat.FetchedPerDay,
		"open": func(x SourceStat) float64 { return float64(x.OpenPct()) },
		"cut":  func(x SourceStat) float64 { return float64(x.CutPct()) },
	}[sortBy]
	if key != nil {
		sort.SliceStable(list, func(i, j int) bool { return key(list[i]) > key(list[j]) })
	}
	var total SourceStat
	for _, x := range list {
		total.Offered += x.Offered
		total.Shown += x.Shown
		total.Cut += x.Cut
		total.Opened += x.Opened
		total.Dismissed += x.Dismissed
		total.Fetched7 += x.Fetched7
		total.Dupes7 += x.Dupes7
		total.Editions, total.Days, total.FetchDays7 = x.Editions, x.Days, x.FetchDays7
	}
	secs, err := sources.ListSections(s.DB)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	bySection, err := sectionStats(s.DB, time.Now().AddDate(0, 0, -days).Unix(), secs, st.EditionCap)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, "admin_stats", 200, Page{Title: "admin · stats", Nav: "admin", Data: struct {
		Days     int
		Windows  []int
		Sort     string
		List     []SourceStat
		Total    SourceStat
		Sections []SectionStat
		Balance  bool
	}{days, windowsFor(st.FactsDays), sortBy, list, total, bySection, st.BalanceSections}})
}

func (s *Server) adminSourceStats(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	st := s.settings()
	now := time.Now()
	if _, err := sources.Get(s.DB, id); errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	var windows []SourceStat
	var labels []string
	for _, days := range windowsFor(st.FactsDays) {
		list, err := sourceStats(s.DB, now, days)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, x := range list {
			if x.Source.ID == id {
				windows = append(windows, x)
				labels = append(labels, strconv.Itoa(days)+" days")
			}
		}
	}
	if len(windows) == 0 {
		http.NotFound(w, r)
		return
	}
	dayRows, err := sourceDays(s.DB, id, now, st.Location(), 14)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reasons, err := sourceCutReasons(s.DB, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, "admin_source_stats", 200, Page{Title: "admin · source stats", Nav: "admin", Data: struct {
		Source    sources.Source
		Windows   []SourceStat
		Labels    []string
		DaysTable []DayRow
		Reasons   CutReasons
		Retention int
	}{windows[0].Source, windows, labels, dayRows, reasons, st.RetentionDays}})
}

// pctText renders Pct values: -1 means no data.
func pctText(p int) string {
	if p < 0 {
		return "–"
	}
	return strconv.Itoa(p) + "%"
}

// dec1 renders a rate with one decimal.
func dec1(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) }

// windowsFor returns the stat windows that fit in the facts retention, capping the longest.
func windowsFor(factsDays int) []int {
	var out []int
	for _, w := range statWindows {
		if w > factsDays {
			w = factsDays
		}
		if len(out) == 0 || out[len(out)-1] != w {
			out = append(out, w)
		}
	}
	return out
}
