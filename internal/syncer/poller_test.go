package syncer

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
)

func TestNormalizeSlug(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.start.gg/tournament/test-9233/details":      "tournament/test-9233",
		"start.gg/tournament/genesis-9-1/event/ultimate-singles": "tournament/genesis-9-1",
		"tournament/abc": "tournament/abc",
		"  My-Local  ":   "tournament/my-local",
		"https://www.start.gg/tournament/x/event/y/brackets/1/2?foo=1": "tournament/x",
	} {
		got, err := NormalizeSlug(in)
		if err != nil || got != want {
			t.Errorf("NormalizeSlug(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := NormalizeSlug("https://example.com/foo bar"); err == nil {
		t.Error("expected error for non-start.gg link")
	}
}

// A group answering with 0 sets (start.gg read lag) must not wipe stored sets,
// and changed sets must be broadcast.
func TestSyncGroupKeepsSetsOnEmptyAnswerAndBroadcasts(t *testing.T) {
	answer := `{"data":{"phaseGroup":{"id":1,"state":2,"sets":{"pageInfo":{"total":1,"totalPages":1},"nodes":[
		{"id":100,"identifier":"A","round":1,"state":1,"updatedAt":10,"slots":[]}]}}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, answer)
	}))
	defer srv.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub := live.NewHub()
	msgs, cancel := hub.Subscribe()
	defer cancel()

	client := startgg.New(startgg.StaticToken("x"), startgg.Options{Endpoint: srv.URL})
	p := New(context.Background(), client, st, hub)
	ctx := context.Background()

	if err := p.SyncGroup(ctx, "1", startgg.PriorityBackground); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-msgs:
		if !strings.HasPrefix(string(m), "event: sets\n") || !strings.Contains(string(m), `"identifier":"A"`) {
			t.Fatalf("unexpected broadcast %q", m)
		}
	case <-time.After(time.Second):
		t.Fatal("no broadcast")
	}

	answer = `{"data":{"phaseGroup":{"id":1,"state":2,"sets":{"pageInfo":{"total":0,"totalPages":0},"nodes":[]}}}}`
	if err := p.SyncGroup(ctx, "1", startgg.PriorityBackground); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.GroupSets(ctx, "1")
	if len(rows) != 1 {
		t.Fatalf("empty answer wiped sets: %d rows", len(rows))
	}
	select {
	case m := <-msgs:
		t.Fatalf("unexpected broadcast after unchanged poll: %q", m)
	default:
	}
}

func TestSortTournaments(t *testing.T) {
	now := int64(1000)
	ts := []TournamentSummary{
		{Name: "old", StartAt: 100, EndAt: 200},
		{Name: "later", StartAt: 3000, EndAt: 3100},
		{Name: "recent", StartAt: 500, EndAt: 600},
		{Name: "running", StartAt: 900, EndAt: 1100},
		{Name: "next", StartAt: 2000, EndAt: 2100},
	}
	sortTournaments(ts, now)
	var got []string
	for _, x := range ts {
		got = append(got, x.Name)
	}
	want := "running,next,later,recent,old"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %v want %s", got, want)
	}
}

// Unpublished tournaments never appear in start.gg's list; ones set up here
// must still be offered, also when start.gg is unreachable.
func TestMyTournamentsMergesRecent(t *testing.T) {
	online := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !online {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		io.WriteString(w, `{"data":{"currentUser":{"id":7,"tournaments":{"pageInfo":{"total":1,"totalPages":1},
			"nodes":[{"id":1,"slug":"tournament/published","name":"Published","startAt":100,"endAt":200,"owner":{"id":7}}]}}}}`)
	}))
	defer srv.Close()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	client := startgg.New(startgg.StaticToken("x"), startgg.Options{Endpoint: srv.URL, MaxRetries: -1})
	p := New(context.Background(), client, st, live.NewHub())
	ctx := context.Background()

	id, slug, name := startgg.ID("2"), "tournament/unpublished", "Unpublished"
	if err := p.rememberTournament(ctx, &Overview{Id: &id, Slug: &slug, Name: &name}); err != nil {
		t.Fatal(err)
	}

	ts, err := p.MyTournaments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || !ts[0].Recent && !ts[1].Recent {
		t.Fatalf("want published + recent, got %+v", ts)
	}
	for _, x := range ts {
		if x.ID == "1" && (!x.IsOwner || x.Recent) {
			t.Fatalf("published entry wrong: %+v", x)
		}
	}

	online = false
	ts, err = p.MyTournaments(ctx)
	if err != nil || len(ts) != 1 || ts[0].Slug != slug {
		t.Fatalf("offline: got %+v, %v", ts, err)
	}
}

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{"Weekly #010": "weekly-010", "Tournament 3": "tournament-3", " FGC  Night! ": "fgc-night"} {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}
