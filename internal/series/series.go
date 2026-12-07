// Package series recognises numbered tournament series ("Weekly #12",
// "Tournament 3") among the TO's tournaments and suggests the next one:
// its name, its date, and the tournament to copy events and phases from.
package series

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Tournament is the part of a tournament this package needs.
type Tournament struct {
	Slug    string
	Name    string
	StartAt int64 // unix seconds, 0 if unknown
}

// Next is the suggested next tournament of a series.
type Next struct {
	Series string `json:"series"` // e.g. "Weekly #"
	Name   string `json:"name"`   // e.g. "Weekly #13"
	// StartAt is the suggested start (unix seconds), 0 without enough history.
	StartAt int64 `json:"startAt"`
	// Template is the latest tournament of the series: its events, phases
	// and stations are offered for the new one.
	TemplateSlug string `json:"templateSlug"`
	TemplateName string `json:"templateName"`
	Count        int    `json:"count"` // tournaments found in the series
}

// Name parts: prefix, optional marker (#, No., Vol., Ep.), number, suffix
// spaces. Only a trailing number counts.
var numbered = regexp.MustCompile(`^(.*?)(\s*(?:#|No\.?\s*|Nr\.?\s*|Vol\.?\s*|Volume\s+|Ep\.?\s*|Episode\s+|Part\s+)?)(\d+)\s*$`)

// Parsed is a tournament name split into series and number.
type Parsed struct {
	Prefix string // text before the number, including marker and spacing
	Number int
	Width  int // digits as written (keeps zero padding: "007")
}

// Parse splits a name into series prefix and trailing number.
func Parse(name string) (Parsed, bool) {
	m := numbered.FindStringSubmatch(strings.TrimSpace(name))
	if m == nil || strings.TrimSpace(m[1]) == "" {
		return Parsed{}, false
	}
	n, err := strconv.Atoi(m[3])
	if err != nil {
		return Parsed{}, false
	}
	prefix := m[1] + m[2]
	if m[2] == "" && !strings.HasSuffix(m[1], " ") {
		// "Weekly12" → keep as is; "Weekly 12" keeps its space via m[1].
		prefix = m[1]
	}
	return Parsed{Prefix: prefix, Number: n, Width: len(m[3])}, true
}

// Format writes the name for number n in the same style.
func (p Parsed) Format(n int) string {
	return p.Prefix + fmt.Sprintf("%0*d", p.Width, n)
}

// key groups names of one series: case and spacing don't matter.
func key(prefix string) string {
	return strings.Join(strings.Fields(strings.ToLower(prefix)), " ")
}

// Suggest finds the series among ts and the next tournament of each, most
// recently active series first. Tournaments without a trailing number are
// ignored. now is used to roll a suggested date into the future.
func Suggest(ts []Tournament, now time.Time) []Next {
	type member struct {
		t Tournament
		p Parsed
	}
	groups := map[string][]member{}
	for _, t := range ts {
		if p, ok := Parse(t.Name); ok {
			k := key(p.Prefix)
			groups[k] = append(groups[k], member{t, p})
		}
	}
	var out []Next
	for _, ms := range groups {
		sort.Slice(ms, func(i, j int) bool { return ms[i].p.Number < ms[j].p.Number })
		last := ms[len(ms)-1]
		taken := map[int]bool{}
		for _, m := range ms {
			taken[m.p.Number] = true
		}
		n := last.p.Number + 1
		for taken[n] {
			n++
		}
		next := Next{
			Series:       strings.TrimSpace(last.p.Prefix),
			Name:         last.p.Format(n),
			TemplateSlug: last.t.Slug,
			TemplateName: last.t.Name,
			Count:        len(ms),
		}
		var dates []int64
		for _, m := range ms {
			if m.t.StartAt > 0 {
				dates = append(dates, m.t.StartAt)
			}
		}
		next.StartAt = nextDate(dates, last.t.StartAt, now)
		out = append(out, next)
	}
	// Most recent template first.
	start := map[string]int64{}
	for _, t := range ts {
		start[t.Slug] = t.StartAt
	}
	sort.SliceStable(out, func(i, j int) bool {
		return start[out[i].TemplateSlug] > start[out[j].TemplateSlug]
	})
	return out
}

// nextDate continues the series' usual rhythm (median gap between events,
// rounded to whole days) from the latest one, rolled forward past now.
func nextDate(dates []int64, last int64, now time.Time) int64 {
	if len(dates) < 2 || last == 0 {
		return 0
	}
	sort.Slice(dates, func(i, j int) bool { return dates[i] < dates[j] })
	var gaps []int64
	for i := 1; i < len(dates); i++ {
		if g := dates[i] - dates[i-1]; g > 0 {
			gaps = append(gaps, g)
		}
	}
	if len(gaps) == 0 {
		return 0
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	const day = 24 * 3600
	gap := (gaps[len(gaps)/2] + day/2) / day * day
	if gap == 0 {
		return 0
	}
	next := last + gap
	for next < now.Unix() {
		next += gap
	}
	return next
}
