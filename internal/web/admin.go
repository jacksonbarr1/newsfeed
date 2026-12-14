package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
	"github.com/jacksonbarr1/newsfeed/internal/edition"
	"github.com/jacksonbarr1/newsfeed/internal/seed"
	"github.com/jacksonbarr1/newsfeed/internal/settings"
	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

type kindOption struct{ Key, Label string }

func kindOptions() []kindOption {
	var out []kindOption
	for k, a := range sources.Adapters {
		out = append(out, kindOption{k, a.Label()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// ---------- sources ----------

func (s *Server) adminSources(w http.ResponseWriter, r *http.Request) {
	list, err := sources.List(s.DB)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var pool []struct {
		ID    int64
		Count int
	}
	rows, err := s.DB.Query(`SELECT source_id, COUNT(*) FROM items WHERE consumed_at IS NULL AND dup_of IS NULL GROUP BY source_id`)
	if err == nil {
		for rows.Next() {
			var p struct {
				ID    int64
				Count int
			}
			rows.Scan(&p.ID, &p.Count)
			pool = append(pool, p)
		}
		rows.Close()
	}
	waiting := map[int64]int{}
	for _, p := range pool {
		waiting[p.ID] = p.Count
	}
	s.render(w, r, "admin_sources", 200, Page{Title: "admin · sources", Nav: "admin",
		Data: struct {
			Sources []sources.Source
			Waiting map[int64]int
		}{list, waiting}})
}

type sourceForm struct {
	Source   sources.Source
	Kinds    []kindOption
	Sections []sources.Section
	IsNew    bool
}

func (s *Server) adminSourceForm(w http.ResponseWriter, r *http.Request) {
	f := sourceForm{Kinds: kindOptions()}
	f.Sections, _ = sources.ListSections(s.DB)
	if r.PathValue("id") == "new" {
		f.IsNew = true
		f.Source = sources.Source{Kind: "rss", Mode: "followed", Weight: 1, FetchIntervalMin: 60, MaxAgeHours: 48, Options: "{}", Enabled: true}
	} else {
		id, ok := pathID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		src, err := sources.Get(s.DB, id)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		f.Source = src
	}
	s.render(w, r, "admin_source", 200, Page{Title: "admin · source", Nav: "admin", Data: f})
}

func formFloat(r *http.Request, k string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue(k)), 64)
	return v
}

func formInt(r *http.Request, k string) int {
	v, _ := strconv.Atoi(strings.TrimSpace(r.FormValue(k)))
	return v
}

func (s *Server) adminSourceSave(w http.ResponseWriter, r *http.Request) {
	var src sources.Source
	isNew := r.PathValue("id") == "new"
	if !isNew {
		id, ok := pathID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		var err error
		if src, err = sources.Get(s.DB, id); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	src.Name = r.FormValue("name")
	src.Kind = r.FormValue("kind")
	src.URL = r.FormValue("url")
	src.Mode = r.FormValue("mode")
	src.Weight = formFloat(r, "weight")
	src.MaxPerEdition = formInt(r, "max_per_edition")
	src.MinScore = formFloat(r, "min_score")
	src.FetchIntervalMin = formInt(r, "fetch_interval_min")
	src.MaxAgeHours = formInt(r, "max_age_hours")
	src.TitleInclude = r.FormValue("title_include")
	src.TitleExclude = r.FormValue("title_exclude")
	src.RequireMatch = r.FormValue("require_match") == "1"
	src.Options = r.FormValue("options")
	src.Enabled = r.FormValue("enabled") == "1"
	src.SectionID = sql.NullInt64{}
	if sid, err := strconv.ParseInt(r.FormValue("section_id"), 10, 64); err == nil && sid > 0 {
		src.SectionID = sql.NullInt64{Int64: sid, Valid: true}
	}
	if err := sources.Save(s.DB, &src); err != nil {
		f := sourceForm{Source: src, Kinds: kindOptions(), IsNew: isNew}
		f.Sections, _ = sources.ListSections(s.DB)
		s.render(w, r, "admin_source", http.StatusUnprocessableEntity, Page{Title: "admin · source", Nav: "admin", Err: err.Error(), Data: f})
		return
	}
	http.Redirect(w, r, "/admin/sources?ok=saved", http.StatusSeeOther)
}

func (s *Server) adminSourceDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := sources.Delete(s.DB, id); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/sources?ok=deleted", http.StatusSeeOther)
}

// adminSourceRetry fetches a source right away (the Retry button next to an error)
// and reports whether it works again. The fetch is capped at 20 s so the request
// finishes well inside the server's write timeout; a slower site keeps its error
// and the collector tries again at the next interval.
func (s *Server) adminSourceRetry(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	src, err := sources.Get(s.DB, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.Fetch == nil {
		if _, err := s.DB.Exec(`UPDATE sources SET next_fetch_at = 0 WHERE id = ?`, id); err != nil {
			s.fail(w, r, err)
			return
		}
		http.Redirect(w, r, "/admin/sources?ok=retry-queued", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	s.Fetch(ctx, src)
	cancel()
	res := "retry-ok"
	if after, err := sources.Get(s.DB, id); err != nil || after.LastError != "" {
		res = "retry-failed"
	}
	http.Redirect(w, r, "/admin/sources?ok="+res, http.StatusSeeOther)
}

// ---------- rules ----------

func (s *Server) rulesPage(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	rules, err := sources.ListRules(s.DB)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	srcs, _ := sources.List(s.DB)
	s.render(w, r, "admin_rules", status, Page{Title: "admin · rules", Nav: "admin", Err: errMsg,
		Data: struct {
			Rules   []sources.Rule
			Sources []sources.Source
		}{rules, srcs}})
}

func (s *Server) adminRules(w http.ResponseWriter, r *http.Request) { s.rulesPage(w, r, 200, "") }

func (s *Server) adminRuleAdd(w http.ResponseWriter, r *http.Request) {
	rule := sources.Rule{Kind: r.FormValue("kind"), Pattern: r.FormValue("pattern"), Weight: formFloat(r, "weight")}
	if sid, err := strconv.ParseInt(r.FormValue("source_id"), 10, 64); err == nil && sid > 0 {
		rule.SourceID = sql.NullInt64{Int64: sid, Valid: true}
	}
	if rule.Kind == "mute" {
		rule.Weight = 0
	}
	if err := sources.AddRule(s.DB, rule); err != nil {
		s.rulesPage(w, r, http.StatusUnprocessableEntity, err.Error())
		return
	}
	http.Redirect(w, r, "/admin/rules?ok=saved", http.StatusSeeOther)
}

func (s *Server) adminRuleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := sources.DeleteRule(s.DB, id); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/rules?ok=deleted", http.StatusSeeOther)
}

// ---------- settings, import/export ----------

type settingsData struct {
	S        settings.Settings
	Sections []sectionRow
	Blank    []int // empty rows for adding sections
	Upcoming []time.Time
}

// sectionRow is one row of the sections table, with its target slots for a full edition.
type sectionRow struct {
	sources.Section
	Target int
}

func sectionRows(secs []sources.Section, cap int) []sectionRow {
	shares := make([]float64, len(secs))
	for i, x := range secs {
		shares[i] = x.Share
	}
	t := edition.Targets(shares, cap)
	out := make([]sectionRow, len(secs))
	for i, x := range secs {
		out[i] = sectionRow{x, t[i]}
	}
	return out
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request, st settings.Settings, secs []sources.Section, status int, errMsg string) {
	d := settingsData{S: st, Sections: sectionRows(secs, st.EditionCap), Blank: []int{1, 2, 3}}
	if slots, err := settings.ParseSlots(st.Slots); err == nil {
		t := time.Now()
		for i := 0; i < 4; i++ {
			n, ok := settings.Next(slots, t, st.Location())
			if !ok {
				break
			}
			d.Upcoming = append(d.Upcoming, n)
			t = n
		}
	}
	s.render(w, r, "admin_settings", status, Page{Title: "admin · settings", Nav: "admin", Err: errMsg, Data: d})
}

func (s *Server) adminSettings(w http.ResponseWriter, r *http.Request) {
	secs, _ := sources.ListSections(s.DB)
	s.settingsPage(w, r, s.settings(), secs, 200, "")
}

// parseSectionTable reads the sections table: rows in order of their position field
// (ties keep table order); a row with an empty name is dropped (deleting that section).
func parseSectionTable(r *http.Request) ([]sources.Section, error) {
	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	ids, names, shares, pos := r.PostForm["sec_id"], r.PostForm["sec_name"], r.PostForm["sec_share"], r.PostForm["sec_pos"]
	if len(names) != len(ids) || len(shares) != len(ids) || len(pos) != len(ids) {
		return nil, fmt.Errorf("sections table is incomplete; reload the page")
	}
	type row struct {
		s   sources.Section
		pos float64
		idx int
	}
	var rows []row
	for i := range ids {
		name := strings.TrimSpace(names[i])
		if name == "" {
			continue
		}
		id, _ := strconv.ParseInt(ids[i], 10, 64)
		sh, err := strconv.ParseFloat(strings.TrimSpace(shares[i]), 64)
		if strings.TrimSpace(shares[i]) == "" {
			sh, err = 1, nil
		}
		if err != nil {
			return nil, fmt.Errorf("share for %q is not a number", name)
		}
		p, err := strconv.ParseFloat(strings.TrimSpace(pos[i]), 64)
		if err != nil {
			p = 1e9 // new rows without a position go last
		}
		rows = append(rows, row{sources.Section{ID: id, Name: name, Share: sh}, p, i})
	}
	sort.SliceStable(rows, func(a, b int) bool { return rows[a].pos < rows[b].pos })
	out := make([]sources.Section, len(rows))
	for i, x := range rows {
		out[i] = x.s
		out[i].Position = i
	}
	return out, nil
}

func (s *Server) adminSettingsSave(w http.ResponseWriter, r *http.Request) {
	st := settings.Settings{
		Timezone:        strings.TrimSpace(r.FormValue("timezone")),
		Slots:           strings.ReplaceAll(r.FormValue("slots"), "\r", ""),
		EditionCap:      formInt(r, "edition_cap"),
		Layout:          r.FormValue("layout"),
		RetentionDays:   formInt(r, "retention_days"),
		FactsDays:       formInt(r, "facts_days"),
		SessionDays:     formInt(r, "session_days"),
		LateBuildHours:  formInt(r, "late_build_hours"),
		FillToCap:       r.FormValue("fill_to_cap") == "1",
		BalanceSections: r.FormValue("balance_sections") == "1",
	}
	secs, err := parseSectionTable(r)
	if err != nil {
		cur, _ := sources.ListSections(s.DB)
		s.settingsPage(w, r, st, cur, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := settings.Save(s.DB, st); err != nil {
		s.settingsPage(w, r, st, secs, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := sources.SaveSectionTable(s.DB, secs); err != nil {
		s.settingsPage(w, r, st, secs, http.StatusUnprocessableEntity, err.Error())
		return
	}
	http.Redirect(w, r, "/admin/settings?ok=saved", http.StatusSeeOther)
}

func (s *Server) adminExport(w http.ResponseWriter, r *http.Request) {
	f, err := seed.Export(s.DB)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="newsfeed-config-`+time.Now().Format("2006-01-02")+`.json"`)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(f)
}

func (s *Server) adminImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var body []byte
	if file, _, err := r.FormFile("file"); err == nil {
		body, _ = io.ReadAll(file)
		file.Close()
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		body = []byte(r.FormValue("json"))
	}
	var f seed.File
	errMsg := ""
	if err := json.Unmarshal(body, &f); err != nil {
		errMsg = "not valid JSON: " + err.Error()
	} else if summary, err := seed.Import(s.DB, f); err != nil {
		errMsg = err.Error()
	} else {
		s.Log.Info("config imported", "summary", summary)
		http.Redirect(w, r, "/admin/settings?ok=imported", http.StatusSeeOther)
		return
	}
	secs, _ := sources.ListSections(s.DB)
	s.settingsPage(w, r, s.settings(), secs, http.StatusUnprocessableEntity, "Import failed: "+errMsg)
}

// ---------- security ----------

type securityData struct {
	Credentials []auth.Credential
	Sessions    []auth.Session
	CodesLeft   int
	NewCodes    []string
	Widget      auth.WidgetToken
	// NewWidgetToken is shown once, right after it is generated.
	NewWidgetToken string
}

func (s *Server) securityPage(w http.ResponseWriter, r *http.Request, newCodes []string, errMsg string) {
	s.securityPageWith(w, r, securityData{NewCodes: newCodes}, errMsg)
}

func (s *Server) securityPageWith(w http.ResponseWriter, r *http.Request, d securityData, errMsg string) {
	var err error
	if d.Credentials, err = s.Auth.ListCredentials(); err != nil {
		s.fail(w, r, err)
		return
	}
	if d.Sessions, err = s.Auth.ListSessions(r); err != nil {
		s.fail(w, r, err)
		return
	}
	d.CodesLeft = s.Auth.RecoveryCodesLeft()
	d.Widget = s.Auth.WidgetTokenInfo()
	s.render(w, r, "admin_security", 200, Page{Title: "admin · security", Nav: "admin", Err: errMsg, Data: d})
}

func (s *Server) adminSecurity(w http.ResponseWriter, r *http.Request) { s.securityPage(w, r, nil, "") }

func (s *Server) adminRevokeSession(w http.ResponseWriter, r *http.Request) {
	if err := s.Auth.RevokeSession(r.PathValue("hash")); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/security?ok=revoked", http.StatusSeeOther)
}

func (s *Server) adminDeleteCredential(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := s.Auth.DeleteCredential(id); err != nil {
		s.securityPage(w, r, nil, err.Error())
		return
	}
	http.Redirect(w, r, "/admin/security?ok=deleted", http.StatusSeeOther)
}

func (s *Server) adminNewRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	codes, err := s.Auth.NewRecoveryCodes()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.securityPage(w, r, codes, "")
}
