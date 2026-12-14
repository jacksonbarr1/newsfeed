package edition

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jacksonbarr1/newsfeed/internal/settings"
	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

// SelectOptions controls how an edition is filled from scored candidates.
type SelectOptions struct {
	Cap     int  // edition size
	Fill    bool // fill free slots with items cut only by their source's max
	Balance bool // share slots between sections by their share

	// Sections, used when Balance is on. Keys are section IDs; sources without a
	// section use Unsectioned (the ID of a section named "Other", or 0).
	Shares      map[int64]float64 // missing = 1
	Order       map[int64]int     // display position, for ties
	Names       map[int64]string  // for the "why" line
	Unsectioned int64
}

// NewSelectOptions builds options from settings and the section list.
func NewSelectOptions(st settings.Settings, secs []sources.Section) SelectOptions {
	o := SelectOptions{Cap: st.EditionCap, Fill: st.FillToCap, Balance: st.BalanceSections,
		Shares: map[int64]float64{}, Order: map[int64]int{}, Names: map[int64]string{0: "Other"}}
	for _, s := range secs {
		o.Shares[s.ID], o.Order[s.ID], o.Names[s.ID] = s.Share, s.Position, s.Name
		if strings.EqualFold(s.Name, "Other") {
			o.Unsectioned = s.ID
		}
	}
	if _, ok := o.Order[0]; !ok {
		o.Order[0] = 1 << 30 // unsectioned items sort last, as on the edition page
	}
	return o
}

func (o SelectOptions) share(k int64) float64 {
	if v, ok := o.Shares[k]; ok {
		return v
	}
	return 1
}

// Select fills an edition. Without balancing: followed sources first (newest first),
// then ranked items by rank, honouring per-source maxima and the cap; with Fill, free
// slots then go to the best items cut only by a source max.
//
// With balancing (see selectBalanced) the same limits apply, but ranked slots are
// shared between sections in proportion to their share.
func Select(cands []Candidate, srcs map[int64]sources.Source, o SelectOptions) (shown, cut []Candidate) {
	followed, ranked := splitSorted(cands)
	if o.Balance {
		return selectBalanced(followed, ranked, srcs, o)
	}
	perSource := map[int64]int{}
	var overMax []Candidate // cut only by their source's max; fill candidates
	place := func(c Candidate) {
		max := srcs[c.SourceID].MaxPerEdition
		switch {
		case max > 0 && perSource[c.SourceID] >= max:
			overMax = append(overMax, c)
		case len(shown) >= o.Cap:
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
	if o.Fill {
		sortByRank(overMax)
	}
	for _, c := range overMax {
		if o.Fill && len(shown) < o.Cap {
			c.Reason += "; filled past source max"
			shown = append(shown, c)
			continue
		}
		c.Reason += "; cut: source max reached"
		cut = append(cut, c)
	}
	return shown, cut
}

func splitSorted(cands []Candidate) (followed, ranked []Candidate) {
	for _, c := range cands {
		if c.Followed {
			followed = append(followed, c)
		} else {
			ranked = append(ranked, c)
		}
	}
	sort.SliceStable(followed, func(i, j int) bool { return followed[i].Published > followed[j].Published })
	sortByRank(ranked)
	return followed, ranked
}

func sortByRank(l []Candidate) {
	sort.SliceStable(l, func(i, j int) bool { return l[i].Rank > l[j].Rank })
}

// selectBalanced fills an edition in four steps:
//
//  1. Followed posts, newest first, up to each source's max: always shown (if the
//     edition has room) and counted toward their section.
//  2. Main pass: sections with a share above 0. Each next slot goes to the section
//     furthest below its fair share (largest share / (2*slots+1), the Sainte-Laguë
//     rule), taking that section's best remaining item within source maxima.
//  3. Leftovers, same rule: (a) sections with share 0, within source maxima;
//     (b) with Fill, items cut only by a source max: positive shares first, then share 0.
//  4. Everything else is cut, with the limit that stopped it.
//
// Ties go to the section whose next item ranks higher, then to section order.
func selectBalanced(followed, ranked []Candidate, srcs map[int64]sources.Source, o SelectOptions) (shown, cut []Candidate) {
	key := func(c Candidate) int64 {
		if s := srcs[c.SourceID]; s.SectionID.Valid {
			return s.SectionID.Int64
		}
		return o.Unsectioned
	}
	perSource := map[int64]int{}
	seats := map[int64]int{}
	atMax := func(c Candidate) bool {
		max := srcs[c.SourceID].MaxPerEdition
		return max > 0 && perSource[c.SourceID] >= max
	}
	name := func(k int64) string {
		if n, ok := o.Names[k]; ok {
			return n
		}
		return "Other"
	}
	place := func(c Candidate, note string) {
		k := key(c)
		perSource[c.SourceID]++
		seats[k]++
		c.Reason += fmt.Sprintf("; section %s #%d%s", name(k), seats[k], note)
		shown = append(shown, c)
	}

	// 1. Followed.
	var overMax []Candidate
	for _, c := range followed {
		switch {
		case atMax(c):
			overMax = append(overMax, c)
		case len(shown) >= o.Cap:
			cut = append(cut, c)
		default:
			place(c, "")
		}
	}

	// Section queues of ranked items, best first.
	queues := map[int64][]Candidate{}
	keySet := map[int64]bool{}
	for _, c := range ranked {
		k := key(c)
		queues[k] = append(queues[k], c)
		keySet[k] = true
	}
	var positive, zero []int64
	for k := range keySet {
		if o.share(k) > 0 {
			positive = append(positive, k)
		} else {
			zero = append(zero, k)
		}
	}
	byOrder := func(l []int64) {
		sort.Slice(l, func(i, j int) bool {
			if o.Order[l[i]] != o.Order[l[j]] {
				return o.Order[l[i]] < o.Order[l[j]]
			}
			return l[i] < l[j]
		})
	}
	byOrder(positive)
	byOrder(zero)

	// run gives slots to sections in keys until the edition is full or they run dry.
	run := func(q map[int64][]Candidate, keys []int64, share func(int64) float64, honourMax bool, note string) {
		for len(shown) < o.Cap {
			best, bestP := int64(0), -1.0
			found := false
			for _, k := range keys {
				for honourMax && len(q[k]) > 0 && atMax(q[k][0]) {
					overMax = append(overMax, q[k][0])
					q[k] = q[k][1:]
				}
				if len(q[k]) == 0 {
					continue
				}
				p := share(k) / float64(2*seats[k]+1)
				// keys are in section order, so on a full tie the earlier section wins.
				if !found || p > bestP || (p == bestP && q[k][0].Rank > q[best][0].Rank) {
					best, bestP, found = k, p, true
				}
			}
			if !found {
				return
			}
			c := q[best][0]
			q[best] = q[best][1:]
			place(c, note)
		}
	}
	equal := func(int64) float64 { return 1 }

	// 2. Main pass, 3a. share-0 sections.
	run(queues, positive, o.share, true, "")
	run(queues, zero, equal, true, "; leftover: share-0 section")

	// 3b. Fill past source maxima.
	if o.Fill && len(shown) < o.Cap {
		fq := map[int64][]Candidate{}
		fkeys := map[int64]bool{}
		sortByRank(overMax)
		for _, c := range overMax {
			k := key(c)
			fq[k] = append(fq[k], c)
			fkeys[k] = true
		}
		overMax = nil
		var fpos, fzero []int64
		for k := range fkeys {
			if o.share(k) > 0 {
				fpos = append(fpos, k)
			} else {
				fzero = append(fzero, k)
			}
		}
		byOrder(fpos)
		byOrder(fzero)
		run(fq, fpos, o.share, false, "; filled past source max")
		run(fq, fzero, equal, false, "; filled past source max; leftover: share-0 section")
		for _, k := range append(fpos, fzero...) {
			overMax = append(overMax, fq[k]...)
		}
	}

	// 4. Cut the rest, saying which limit stopped each item.
	for _, l := range queues {
		overMax = append(overMax, l...)
	}
	for _, c := range overMax {
		if atMax(c) {
			c.Reason += "; cut: source max reached"
		} else {
			c.Reason += fmt.Sprintf("; section %s had %d; cut: edition cap reached", name(key(c)), seats[key(c)])
		}
		cut = append(cut, c)
	}
	for i := range cut {
		if !strings.Contains(cut[i].Reason, "; cut: ") {
			cut[i].Reason += "; cut: edition cap reached"
		}
	}
	return shown, cut
}

// Targets returns each section's slots for a full edition of size cap when every
// section has plenty of items: the preview on the settings page and the stats target.
// shares[i] is section i's share (0 = leftovers only, never targeted).
func Targets(shares []float64, cap int) []int {
	seats := make([]int, len(shares))
	for n := 0; n < cap; n++ {
		best, bestP := -1, 0.0
		for i, s := range shares {
			if s <= 0 {
				continue
			}
			if p := s / float64(2*seats[i]+1); best < 0 || p > bestP {
				best, bestP = i, p
			}
		}
		if best < 0 {
			break
		}
		seats[best]++
	}
	return seats
}
