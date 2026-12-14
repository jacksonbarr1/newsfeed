package edition

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

func TestScoreAndSelect(t *testing.T) {
	now := time.Now()
	srcs := map[int64]sources.Source{
		1: {ID: 1, Name: "blog", Mode: "followed", Weight: 1, MaxPerEdition: 2, MaxAgeHours: 48},
		2: {ID: 2, Name: "hn", Mode: "ranked", Weight: 1, MaxPerEdition: 3, MinScore: 100, MaxAgeHours: 48},
		3: {ID: 3, Name: "dive", Mode: "ranked", Weight: 1, MaxAgeHours: 48, TitleExclude: "nightly"},
	}
	sc := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: true} }
	h := func(n int) int64 { return now.Add(-time.Duration(n) * time.Hour).Unix() }
	cands := []Candidate{
		{ItemID: 1, SourceID: 1, Title: "post a", Published: h(1)},
		{ItemID: 2, SourceID: 1, Title: "post b", Published: h(2)},
		{ItemID: 3, SourceID: 1, Title: "post c", Published: h(3)},                 // over blog max
		{ItemID: 10, SourceID: 2, Title: "hn low", Published: h(1), Score: sc(50)}, // below min score
		{ItemID: 11, SourceID: 2, Title: "hn 1", Published: h(1), Score: sc(500)},
		{ItemID: 12, SourceID: 2, Title: "hn 2", Published: h(1), Score: sc(300)},
		{ItemID: 13, SourceID: 2, Title: "hn 3", Published: h(1), Score: sc(200)},
		{ItemID: 14, SourceID: 2, Title: "hn 4", Published: h(1), Score: sc(150)}, // over hn max
		{ItemID: 20, SourceID: 3, Title: "Cost overruns on megaprojects", Published: h(20)},
		{ItemID: 21, SourceID: 3, Title: "Crane news", Published: h(1)},
		{ItemID: 22, SourceID: 3, Title: "2.10 nightly", Published: h(1)},     // excluded
		{ItemID: 23, SourceID: 3, Title: "Spam spam crypto", Published: h(1)}, // muted
	}
	rules := []sources.Rule{
		{Kind: "boost", Pattern: "cost", Weight: 0.5, SourceID: sql.NullInt64{Int64: 3, Valid: true}},
		{Kind: "mute", Pattern: "/crypto|nft/"},
	}
	dists := map[int64][]float64{2: {50, 150, 200, 300, 500}}
	scored := Score(cands, srcs, rules, dists, now)
	for _, c := range scored {
		if c.ItemID == 10 || c.ItemID == 22 || c.ItemID == 23 {
			t.Fatalf("item %d should have been filtered", c.ItemID)
		}
	}
	shown, cut := Select(scored, srcs, SelectOptions{Cap: 6})
	var got []int64
	for _, c := range shown {
		got = append(got, c.ItemID)
	}
	// Followed first (newest first, max 2). Then ranked: "Cost overruns" 0.58 recency + 0.5 boost = 1.08,
	// "Crane news" 0.98, hn1 p90 = 0.9, hn2 p70 = 0.7; the cap of 6 cuts the rest.
	want := []int64{1, 2, 20, 21, 11, 12}
	if len(got) != len(want) {
		t.Fatalf("shown = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("shown = %v, want %v", got, want)
		}
	}
	if len(cut) != len(scored)-len(shown) {
		t.Fatalf("cut %d + shown %d != scored %d", len(cut), len(shown), len(scored))
	}

	// Cap 10: the normal pass places 7 (blog 2, dive 2, hn 3) and stops there; "post c" (blog over
	// max) and "hn 4" (hn over max) are cut. With fill, both are added, best rank first.
	ids := func(l []Candidate) (out []int64) {
		for _, c := range l {
			out = append(out, c.ItemID)
		}
		return
	}
	shown, cut = Select(scored, srcs, SelectOptions{Cap: 10})
	if got := ids(shown); len(got) != 7 || len(cut) != 2 {
		t.Fatalf("no fill: shown %v, cut %v", got, ids(cut))
	}
	for _, c := range cut {
		if !strings.HasSuffix(c.Reason, "cut: source max reached") {
			t.Fatalf("no fill: reason %q", c.Reason)
		}
	}
	shown, cut = Select(scored, srcs, SelectOptions{Cap: 10, Fill: true})
	got = ids(shown)
	if len(got) != 9 || len(cut) != 0 || got[7] != 3 || got[8] != 14 {
		t.Fatalf("fill: shown %v, cut %v (want ... 3, 14 appended)", got, ids(cut))
	}
	if !strings.HasSuffix(shown[8].Reason, "filled past source max") {
		t.Fatalf("fill: reason %q", shown[8].Reason)
	}
	// Fill never exceeds the cap: cap 8 takes only the best of the two.
	shown, cut = Select(scored, srcs, SelectOptions{Cap: 8, Fill: true})
	if got := ids(shown); len(got) != 8 || got[7] != 3 || len(cut) != 1 || cut[0].ItemID != 14 {
		t.Fatalf("fill cap 8: shown %v, cut %v", got, ids(cut))
	}
}

func TestPercentile(t *testing.T) {
	d := []float64{10, 20, 30, 40}
	if p := percentile(d, 40); p != 0.875 {
		t.Errorf("p(40) = %v", p)
	}
	if p := percentile(d, 5); p != 0 {
		t.Errorf("p(5) = %v", p)
	}
	if p := percentile(nil, 5); p != 0.5 {
		t.Errorf("empty = %v", p)
	}
}
