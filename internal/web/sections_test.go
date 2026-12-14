package web

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
	"github.com/jacksonbarr1/newsfeed/internal/db"
	"github.com/jacksonbarr1/newsfeed/internal/seed"
	"github.com/jacksonbarr1/newsfeed/internal/settings"
	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

func TestSectionsTableAndBalanceSetting(t *testing.T) {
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
	exec(`INSERT INTO sections(id, name, position) VALUES (1, 'Tech', 0), (2, 'Games', 1), (3, 'Money', 2)`)
	exec(`INSERT INTO sources(id, name, kind, created_at, section_id) VALUES (1, 'HN', 'hn', 0, 1), (2, 'RPS', 'rss', 0, 2), (3, 'MMM', 'rss', 0, 3)`)
	exec(`UPDATE sources SET url = 'https://example.com/' || id || '.xml'`)
	a, err := auth.New(d, "https://newsfeed.example")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(d, a, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	h, cookie := s.Handler(), loginCookie(t, a)
	base := url.Values{"timezone": {"America/New_York"}, "slots": {"08:00\n16:00"}, "edition_cap": {"20"}, "layout": {"sections"},
		"retention_days": {"7"}, "facts_days": {"90"}, "session_days": {"30"}, "late_build_hours": {"6"}, "fill_to_cap": {"1"}}
	post := func(rows [][4]string, balance bool) (int, string) {
		t.Helper()
		v := url.Values{}
		for k, x := range base {
			v[k] = x
		}
		if balance {
			v.Set("balance_sections", "1")
		}
		for _, r := range rows { // id, pos, name, share
			v.Add("sec_id", r[0])
			v.Add("sec_pos", r[1])
			v.Add("sec_name", r[2])
			v.Add("sec_share", r[3])
		}
		req := httptest.NewRequest("POST", "/admin/settings", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://newsfeed.example")
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	sectionOf := func(src int) string {
		var n string
		d.QueryRow(`SELECT COALESCE((SELECT name FROM sections WHERE id = sources.section_id), '') FROM sources WHERE id = ?`, src).Scan(&n)
		return n
	}

	// Rename Games -> Gaming (keeps RPS), swap order, set shares, delete Money, add Science, balance on.
	code, body := post([][4]string{{"1", "2", "Tech", "3"}, {"2", "1", "Gaming", "1.5"}, {"3", "3", "", "1"}, {"0", "", "Science", "0"}}, true)
	if code != 303 {
		t.Fatalf("save: %d %s", code, body)
	}
	secs, _ := sources.ListSections(d)
	var got []string
	for _, x := range secs {
		got = append(got, x.Name+"="+ftoa(x.Share))
	}
	if strings.Join(got, ",") != "Gaming=1.5,Tech=3,Science=0" {
		t.Fatalf("sections after save: %v", got)
	}
	if sectionOf(2) != "Gaming" || sectionOf(1) != "Tech" || sectionOf(3) != "" {
		t.Fatalf("source sections: HN %q RPS %q MMM %q", sectionOf(1), sectionOf(2), sectionOf(3))
	}
	if st, _ := settings.Load(d); !st.BalanceSections || !st.FillToCap {
		t.Fatalf("settings: %+v", st)
	}

	// Swapping two names in one save works (two-phase rename).
	secs, _ = sources.ListSections(d)
	idOf := map[string]string{}
	for _, x := range secs {
		idOf[x.Name] = ftoa(float64(x.ID))
	}
	if code, body := post([][4]string{{idOf["Gaming"], "1", "Tech", "1"}, {idOf["Tech"], "2", "Gaming", "1"}, {idOf["Science"], "3", "Science", "0"}}, true); code != 303 {
		t.Fatalf("swap: %d %s", code, body)
	}
	if sectionOf(1) != "Gaming" || sectionOf(2) != "Tech" {
		t.Fatalf("after swap: HN %q RPS %q", sectionOf(1), sectionOf(2))
	}

	// Invalid input is refused with the page re-rendered; nothing changes.
	for _, rows := range [][][4]string{
		{{"0", "1", "A", "x"}},                       // share not a number
		{{"0", "1", "A", "-1"}},                      // negative share
		{{"0", "1", "A", "1"}, {"0", "2", "a", "1"}}, // duplicate name
	} {
		if code, _ := post(rows, true); code != 422 {
			t.Fatalf("invalid %v: %d", rows, code)
		}
	}
	if secs2, _ := sources.ListSections(d); len(secs2) != 3 {
		t.Fatalf("invalid save changed sections: %v", secs2)
	}

	// The settings page shows the table with targets; stats shows the section table.
	for path, want := range map[string]string{"/admin/settings": `id="sections"`, "/admin/stats": "By section"} {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("GET %s: %d", path, w.Code)
		}
	}

	// Export/import round trip keeps shares and the balance setting; an older file keeps them too.
	f, err := seed.Export(d)
	if err != nil {
		t.Fatal(err)
	}
	if f.SectionShares["Science"] != 0 || f.SectionShares["Tech"] != 1 || f.Settings.BalanceSections == nil || !*f.Settings.BalanceSections {
		t.Fatalf("export: %+v %+v", f.SectionShares, f.Settings)
	}
	sources.SetSectionShare(d, "Science", 2)
	if _, err := seed.Import(d, f); err != nil {
		t.Fatal(err)
	}
	if secs, _ := sources.ListSections(d); secs[2].Name != "Science" || secs[2].Share != 0 {
		t.Fatalf("import shares: %+v", secs)
	}
	old := f
	old.SectionShares, old.Settings.BalanceSections = nil, nil
	if _, err := seed.Import(d, old); err != nil {
		t.Fatal(err)
	}
	if st, _ := settings.Load(d); !st.BalanceSections {
		t.Fatal("older file without balance_sections turned balancing off")
	}
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
