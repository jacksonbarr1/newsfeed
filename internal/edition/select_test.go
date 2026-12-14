package edition

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

// fixture builds sources and candidates: spec maps source name -> section ID (0 = none),
// max per edition, followed, and number of items. Ranks decrease within a source.
type srcSpec struct {
	section  int64
	max      int
	followed bool
	items    int
}

func fixture(spec map[string]srcSpec) (map[int64]sources.Source, []Candidate, map[int64]string) {
	srcs := map[int64]sources.Source{}
	var cands []Candidate
	names := map[int64]string{}
	id := int64(0)
	for _, name := range sortedKeys(spec) {
		sp := spec[name]
		id++
		s := sources.Source{ID: id, Name: name, MaxPerEdition: sp.max}
		if sp.section > 0 {
			s.SectionID = sql.NullInt64{Int64: sp.section, Valid: true}
		}
		srcs[id] = s
		for i := 0; i < sp.items; i++ {
			item := id*100 + int64(i)
			names[item] = name
			cands = append(cands, Candidate{ItemID: item, SourceID: id, Followed: sp.followed,
				Rank: 1 - float64(i)*0.01, Published: 1000 - int64(i)})
		}
	}
	return srcs, cands, names
}

func sortedKeys(m map[string]srcSpec) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// countBy returns shown items per source name, and checks every candidate is shown or cut once.
func countBy(t *testing.T, cands, shown, cut []Candidate, names map[int64]string) map[string]int {
	t.Helper()
	seen := map[int64]int{}
	for _, c := range shown {
		seen[c.ItemID]++
	}
	for _, c := range cut {
		seen[c.ItemID]++
		if !strings.Contains(c.Reason, "cut: ") {
			t.Errorf("cut item %d has no cut reason: %q", c.ItemID, c.Reason)
		}
	}
	for _, c := range cands {
		if seen[c.ItemID] != 1 {
			t.Fatalf("item %d appears %d times in shown+cut", c.ItemID, seen[c.ItemID])
		}
	}
	out := map[string]int{}
	for _, c := range shown {
		out[names[c.ItemID]]++
	}
	return out
}

func opts(cap int, fill bool, shares map[int64]float64) SelectOptions {
	o := SelectOptions{Cap: cap, Fill: fill, Balance: true, Shares: shares, Order: map[int64]int{0: 1 << 30},
		Names: map[int64]string{0: "Other"}}
	for k := range shares {
		o.Order[k] = int(k)
		o.Names[k] = fmt.Sprintf("S%d", k)
	}
	return o
}

func TestBalancedEqualShares(t *testing.T) {
	srcs, cands, names := fixture(map[string]srcSpec{"a": {1, 0, false, 9}, "b": {2, 0, false, 9}, "c": {3, 0, false, 9}})
	shown, cut := Select(cands, srcs, opts(6, false, map[int64]float64{1: 1, 2: 1, 3: 1}))
	if got := countBy(t, cands, shown, cut, names); !reflect.DeepEqual(got, map[string]int{"a": 2, "b": 2, "c": 2}) {
		t.Fatalf("equal shares: %v", got)
	}
	if !strings.Contains(shown[0].Reason, "section S1 #1") {
		t.Fatalf("why line: %q", shown[0].Reason)
	}
}

func TestBalancedProportional(t *testing.T) {
	srcs, cands, names := fixture(map[string]srcSpec{"tech": {1, 0, false, 30}, "biz": {2, 0, false, 30}, "fun": {3, 0, false, 30}})
	shown, cut := Select(cands, srcs, opts(12, false, map[int64]float64{1: 3, 2: 2, 3: 1}))
	if got := countBy(t, cands, shown, cut, names); !reflect.DeepEqual(got, map[string]int{"tech": 6, "biz": 4, "fun": 2}) {
		t.Fatalf("3:2:1 of 12: %v", got)
	}
}

func TestBalancedStarvedSectionGivesWay(t *testing.T) {
	srcs, cands, names := fixture(map[string]srcSpec{"a": {1, 0, false, 1}, "b": {2, 0, false, 9}, "c": {3, 0, false, 9}})
	shown, cut := Select(cands, srcs, opts(7, false, map[int64]float64{1: 1, 2: 1, 3: 1}))
	got := countBy(t, cands, shown, cut, names)
	if len(shown) != 7 || got["a"] != 1 || got["b"] != 3 || got["c"] != 3 {
		t.Fatalf("starved section: %v", got)
	}
}

func TestBalancedShareZeroOnlyLeftovers(t *testing.T) {
	shares := map[int64]float64{1: 1, 2: 1, 9: 0}
	// Plenty elsewhere: the share-0 section gets nothing.
	srcs, cands, names := fixture(map[string]srcSpec{"a": {1, 0, false, 9}, "b": {2, 0, false, 9}, "z": {9, 0, false, 9}})
	shown, cut := Select(cands, srcs, opts(6, false, shares))
	if got := countBy(t, cands, shown, cut, names); got["z"] != 0 || len(shown) != 6 {
		t.Fatalf("share 0 with plenty elsewhere: %v", got)
	}
	// Others run dry: share 0 takes the leftovers, marked as such.
	srcs, cands, names = fixture(map[string]srcSpec{"a": {1, 0, false, 2}, "b": {2, 0, false, 1}, "z": {9, 0, false, 9}})
	shown, cut = Select(cands, srcs, opts(6, false, shares))
	if got := countBy(t, cands, shown, cut, names); got["z"] != 3 || len(shown) != 6 {
		t.Fatalf("share 0 leftovers: %v", got)
	}
	if !strings.HasSuffix(shown[5].Reason, "leftover: share-0 section") {
		t.Fatalf("leftover why: %q", shown[5].Reason)
	}
}

func TestBalancedFollowedGuaranteed(t *testing.T) {
	// Four followed posts in A exceed A's fair half of 6; they all show, and count toward A.
	srcs, cands, names := fixture(map[string]srcSpec{"blog": {1, 0, true, 4}, "news": {1, 0, false, 9}, "b": {2, 0, false, 9}})
	shown, cut := Select(cands, srcs, opts(6, false, map[int64]float64{1: 1, 2: 1}))
	got := countBy(t, cands, shown, cut, names)
	if got["blog"] != 4 || got["news"] != 0 || got["b"] != 2 {
		t.Fatalf("followed guaranteed: %v", got)
	}
	// A followed source's own max still applies.
	srcs, cands, names = fixture(map[string]srcSpec{"blog": {1, 2, true, 4}, "b": {2, 0, false, 9}})
	shown, cut = Select(cands, srcs, opts(6, false, map[int64]float64{1: 1, 2: 1}))
	if got := countBy(t, cands, shown, cut, names); got["blog"] != 2 || got["b"] != 4 {
		t.Fatalf("followed max: %v", got)
	}
}

func TestBalancedFill(t *testing.T) {
	spec := map[string]srcSpec{"a": {1, 1, false, 9}, "b": {2, 1, false, 9}}
	shares := map[int64]float64{1: 1, 2: 1}
	srcs, cands, names := fixture(spec)
	shown, cut := Select(cands, srcs, opts(4, false, shares))
	if got := countBy(t, cands, shown, cut, names); len(shown) != 2 || got["a"] != 1 || got["b"] != 1 {
		t.Fatalf("no fill: %v", got)
	}
	for _, c := range cut {
		if !strings.HasSuffix(c.Reason, "cut: source max reached") {
			t.Fatalf("no fill reason: %q", c.Reason)
		}
	}
	shown, cut = Select(cands, srcs, opts(4, true, shares))
	if got := countBy(t, cands, shown, cut, names); len(shown) != 4 || got["a"] != 2 || got["b"] != 2 {
		t.Fatalf("fill stays balanced: %v", got)
	}
	if !strings.Contains(shown[3].Reason, "filled past source max") {
		t.Fatalf("fill why: %q", shown[3].Reason)
	}
	// Fill: positive shares before share-0 sections.
	srcs, cands, names = fixture(map[string]srcSpec{"a": {1, 1, false, 9}, "z": {9, 1, false, 9}})
	shown, cut = Select(cands, srcs, opts(4, true, map[int64]float64{1: 1, 9: 0}))
	if got := countBy(t, cands, shown, cut, names); got["a"] != 3 || got["z"] != 1 {
		t.Fatalf("fill order with share 0: %v", got)
	}
}

func TestBalancedUnsectionedUsesOther(t *testing.T) {
	// Section 5 is "Other"; a source without a section shares its slots.
	srcs, cands, names := fixture(map[string]srcSpec{"loose": {0, 0, false, 9}, "other": {5, 0, false, 9}, "a": {1, 0, false, 9}})
	o := opts(4, false, map[int64]float64{1: 1, 5: 1})
	o.Unsectioned = 5
	shown, cut := Select(cands, srcs, o)
	if got := countBy(t, cands, shown, cut, names); got["a"] != 2 || got["loose"]+got["other"] != 2 {
		t.Fatalf("unsectioned -> Other: %v", got)
	}
}

func TestBalancedCapCutReason(t *testing.T) {
	srcs, cands, names := fixture(map[string]srcSpec{"a": {1, 0, false, 5}})
	shown, cut := Select(cands, srcs, opts(2, true, map[int64]float64{1: 1}))
	countBy(t, cands, shown, cut, names)
	if len(cut) != 3 || !strings.HasSuffix(cut[0].Reason, "section S1 had 2; cut: edition cap reached") {
		t.Fatalf("cap cut: %d %q", len(cut), cut[0].Reason)
	}
}

func TestTargets(t *testing.T) {
	shares := []float64{3, 2, 1.5, 1, 1, 1, 1, 0.5, 1}
	if got := Targets(shares, 20); !reflect.DeepEqual(got, []int{5, 3, 2, 2, 2, 2, 2, 1, 1}) {
		t.Fatalf("cap 20: %v", got)
	}
	if got := Targets(shares, 25); !reflect.DeepEqual(got, []int{7, 4, 3, 2, 2, 2, 2, 1, 2}) {
		t.Fatalf("cap 25: %v", got)
	}
	if got := Targets([]float64{1, 0}, 3); !reflect.DeepEqual(got, []int{3, 0}) {
		t.Fatalf("share 0: %v", got)
	}
	if got := Targets([]float64{0}, 3); !reflect.DeepEqual(got, []int{0}) {
		t.Fatalf("all zero: %v", got)
	}
}
