package series

import (
	"testing"
	"time"
)

func TestParseAndFormat(t *testing.T) {
	cases := []struct {
		in, next string
	}{
		{"Tournament 2", "Tournament 3"},
		{"Weekly #009", "Weekly #010"},
		{"Weekly #9", "Weekly #10"},
		{"FGC Night Vol. 4", "FGC Night Vol. 5"},
		{"Smash Ep 12", "Smash Ep 13"},
		{"Kampfabend Nr. 7", "Kampfabend Nr. 8"},
		{"Weekly12", "Weekly13"},
		{"  Tournament 1  ", "Tournament 2"},
	}
	for _, c := range cases {
		p, ok := Parse(c.in)
		if !ok {
			t.Errorf("%q: not parsed", c.in)
			continue
		}
		if got := p.Format(p.Number + 1); got != c.next {
			t.Errorf("%q → %q, want %q", c.in, got, c.next)
		}
	}
	for _, bad := range []string{"Summer Major", "2024", "", "#5"} {
		if _, ok := Parse(bad); ok {
			t.Errorf("%q should not be a numbered name", bad)
		}
	}
}

func day(y int, m time.Month, d int) int64 { return time.Date(y, m, d, 18, 0, 0, 0, time.UTC).Unix() }

func TestSuggest(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	ts := []Tournament{
		{Slug: "tournament/tournament-1", Name: "Tournament 1", StartAt: day(2026, 11, 14)},
		{Slug: "tournament/tournament-2", Name: "tournament 2", StartAt: day(2026, 11, 21)},
		{Slug: "tournament/weekly-9", Name: "Weekly #009", StartAt: day(2026, 6, 1)},
		{Slug: "tournament/summer", Name: "Summer Major", StartAt: day(2026, 8, 1)},
	}
	got := Suggest(ts, now)
	if len(got) != 2 {
		t.Fatalf("got %d series: %+v", len(got), got)
	}
	first := got[0]
	if first.Name != "tournament 3" || first.TemplateSlug != "tournament/tournament-2" || first.Count != 2 {
		t.Fatalf("first suggestion %+v", first)
	}
	// Weekly rhythm (7 days) from Nov 21, rolled past now: Nov 28, Dec 5 → Dec 12.
	if want := day(2026, 12, 12); first.StartAt != want {
		t.Fatalf("date %v, want %v", time.Unix(first.StartAt, 0).UTC(), time.Unix(want, 0).UTC())
	}
	// A single tournament: name only, no date guess.
	if got[1].Name != "Weekly #010" || got[1].StartAt != 0 {
		t.Fatalf("second suggestion %+v", got[1])
	}
}

func TestSuggestSkipsTakenNumbers(t *testing.T) {
	ts := []Tournament{{Name: "Cup 1"}, {Name: "Cup 3"}, {Name: "Cup 4"}}
	if got := Suggest(ts, time.Now()); got[0].Name != "Cup 5" {
		t.Fatalf("got %+v", got)
	}
}
