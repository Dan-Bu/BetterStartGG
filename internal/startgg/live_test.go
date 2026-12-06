package startgg

import (
	"bufio"
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Live tests hit the real start.gg API. They run only when STARTGG_TOKEN is
// set (in the environment or the repo's .env) and only read data, except
// where a test says otherwise. Use a private test tournament.

func liveEnv(t *testing.T) (token, tournamentSlug string) {
	t.Helper()
	loadDotEnv("../../.env")
	token = os.Getenv("STARTGG_TOKEN")
	if token == "" {
		t.Skip("STARTGG_TOKEN not set; skipping live test")
	}
	m := regexp.MustCompile(`tournament/[^/?#]+`).FindString(os.Getenv("STARTGG_TEST_TOURNAMENT"))
	return token, m
}

// loadDotEnv sets variables from a KEY=VALUE file without overriding the environment.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, strings.Trim(v, `"'`))
		}
	}
}

func TestLiveCurrentUser(t *testing.T) {
	token, _ := liveEnv(t)
	c := New(StaticToken(token), Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := CurrentUser(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if resp.CurrentUser == nil || resp.CurrentUser.Id == nil {
		t.Fatalf("no current user: %+v", resp)
	}
	t.Logf("current user id %s", *resp.CurrentUser.Id)
}

func TestLiveTournamentOverview(t *testing.T) {
	token, slug := liveEnv(t)
	if slug == "" {
		t.Skip("STARTGG_TEST_TOURNAMENT not set")
	}
	c := New(StaticToken(token), Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := TournamentOverview(ctx, c, slug)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Tournament == nil {
		t.Fatalf("tournament %s not found", slug)
	}
	t.Logf("tournament %s: %d events", *resp.Tournament.Name, len(resp.Tournament.Events))
}
