package syncer

import (
	"context"
	"regexp"
	"strings"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// FindMyTournament looks for a tournament the logged-in TO owns or
// administers by its exact name (after it was just created on start.gg).
// start.gg's admin list leaves out unpublished tournaments, so the slug
// start.gg usually derives from the name is tried as well.
func (p *Poller) FindMyTournament(ctx context.Context, name string) (string, error) {
	want := normName(name)
	mine, err := p.MyTournaments(ctx)
	if err != nil {
		return "", err
	}
	for _, t := range mine {
		if normName(t.Name) == want && !t.Recent {
			return t.Slug, nil
		}
	}
	slug := "tournament/" + Slugify(name)
	ov, err := p.LoadTournament(ctx, slug)
	if err != nil || ov == nil || normName(deref(ov.Name)) != want {
		return "", nil // not there (yet)
	}
	// Same name could be someone else's tournament: require admin rights.
	me, err := startgg.CurrentUser(ctx, p.client)
	if err != nil || me.CurrentUser == nil || me.CurrentUser.Id == nil {
		return "", err
	}
	adm, err := startgg.TournamentAdmins(ctx, p.client, slug)
	if err != nil || adm.Tournament == nil {
		return "", err
	}
	uid := *me.CurrentUser.Id
	if o := adm.Tournament.Owner; o != nil && o.Id != nil && *o.Id == uid {
		return slug, nil
	}
	for _, a := range adm.Tournament.Admins {
		if a != nil && a.Id != nil && *a.Id == uid {
			return slug, nil
		}
	}
	return "", nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify turns a name into start.gg's usual slug form ("Weekly #010" → "weekly-010").
func Slugify(name string) string {
	return strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
}

func normName(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}
