package actions

import (
	"context"
	"errors"
	"testing"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// Set A of the fixture: Gryphon vs Rat.
var (
	pGryphon = Player{UserID: "u1", Tag: "Gryphon", Entrants: []string{gryphon}}
	pRat     = Player{UserID: "u2", Tag: "Rat", Entrants: []string{rat}}
	pOther   = Player{UserID: "u3", Tag: "Fox", Entrants: []string{"999"}}
	aGryphon = Actor{Session: "s1", Name: "Gryphon"}
	aRat     = Actor{Session: "s2", Name: "Rat"}
)

func gryphonWins(a, b int) ReportPayload {
	return ReportPayload{WinnerID: gryphon, Scores: map[string]int{gryphon: a, rat: b}}
}

func TestClaimWaitsForOpponent(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	if _, err := e.svc.Claim(ctx, aGryphon, pOther, "g1", "A", gryphonWins(2, 0)); !errors.Is(err, ErrNotYours) {
		t.Fatalf("outsider: %v", err)
	}
	if _, err := e.svc.Claim(ctx, aGryphon, pGryphon, "g1", "A", ReportPayload{WinnerID: gryphon, Scores: map[string]int{gryphon: 0, rat: 2}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("winner with fewer games: %v", err)
	}
	res, err := e.svc.Claim(ctx, aGryphon, pGryphon, "g1", "A", gryphonWins(2, 1))
	if err != nil || res != ClaimWaiting {
		t.Fatalf("claim: %s %v", res, err)
	}
	// Nothing goes to start.gg yet, and the set is unchanged.
	if snap := e.svc.Snapshot(ctx); snap.Pending != 0 {
		t.Fatalf("queued before confirmation: %+v", snap)
	}
	if s := e.state(t, "A"); deref(s.State) == startgg.SetStateCompleted {
		t.Fatal("set completed before confirmation")
	}
	// The reporter cannot confirm their own report.
	if err := e.svc.ConfirmClaim(ctx, aGryphon, &pGryphon, "g1", "A", true); !errors.Is(err, ErrNotYours) {
		t.Fatalf("self-confirm: %v", err)
	}
	// The opponent confirms: queued with their login, claim gone.
	if err := e.svc.ConfirmClaim(ctx, aRat, &pRat, "g1", "A", true); err != nil {
		t.Fatal(err)
	}
	snap := e.svc.Snapshot(ctx)
	if snap.Pending != 1 || snap.Items[0].ActorName != "Rat" {
		t.Fatalf("outbox %+v", snap)
	}
	if s := e.state(t, "A"); deref(s.State) != startgg.SetStateCompleted {
		t.Fatal("set not completed locally")
	}
	if len(e.svc.Claims(ctx)) != 0 {
		t.Fatal("claim kept after confirmation")
	}
}

func TestClaimBothReportSameResult(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if res, _ := e.svc.Claim(ctx, aRat, pRat, "g1", "A", ReportPayload{WinnerID: gryphon}); res != ClaimWaiting {
		t.Fatalf("first: %s", res)
	}
	// Same winner (with scores this time): that confirms it.
	res, err := e.svc.Claim(ctx, aGryphon, pGryphon, "g1", "A", gryphonWins(2, 0))
	if err != nil || res != ClaimSent {
		t.Fatalf("second: %s %v", res, err)
	}
	if snap := e.svc.Snapshot(ctx); snap.Pending != 1 {
		t.Fatalf("outbox %+v", snap)
	}
}

func TestClaimDisputeAndTO(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, _ = e.svc.Claim(ctx, aGryphon, pGryphon, "g1", "A", gryphonWins(2, 1))
	// Rat says otherwise: disputed, nothing sent.
	res, err := e.svc.Claim(ctx, aRat, pRat, "g1", "A", ReportPayload{WinnerID: rat, Scores: map[string]int{rat: 2, gryphon: 1}})
	if err != nil || res != ClaimDispute {
		t.Fatalf("dispute: %s %v", res, err)
	}
	cs := e.svc.Claims(ctx)
	if len(cs) != 1 || cs[0].State != ClaimDisputed || cs[0].DisputedBy != "Rat" {
		t.Fatalf("claims %+v", cs)
	}
	if snap := e.svc.Snapshot(ctx); snap.Pending != 0 {
		t.Fatal("disputed result was sent")
	}
	// A TO rejects it: gone, nothing sent.
	if err := e.svc.ConfirmClaim(ctx, to, nil, "g1", "A", false); err != nil {
		t.Fatal(err)
	}
	if len(e.svc.Claims(ctx)) != 0 || e.svc.Snapshot(ctx).Pending != 0 {
		t.Fatal("rejected claim kept or sent")
	}
	// New claim, confirmed by a TO.
	_, _ = e.svc.Claim(ctx, aGryphon, pGryphon, "g1", "A", gryphonWins(2, 0))
	if err := e.svc.ConfirmClaim(ctx, to, nil, "g1", "A", true); err != nil {
		t.Fatal(err)
	}
	if snap := e.svc.Snapshot(ctx); snap.Pending != 1 || snap.Items[0].ActorName != "TO" {
		t.Fatalf("outbox %+v", snap)
	}
}

func TestTOReportClearsClaim(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, _ = e.svc.Claim(ctx, aGryphon, pGryphon, "g1", "A", gryphonWins(2, 0))
	if _, err := e.svc.Do(ctx, to, Request{Kind: KindReport, GroupID: "g1", Identifier: "A", Report: &ReportPayload{WinnerID: rat}}); err != nil {
		t.Fatal(err)
	}
	if cs, _ := e.store.Claims(ctx); len(cs) != 0 {
		t.Fatalf("claim kept after TO report: %+v", cs)
	}
}
