package api

import "testing"

func TestProfileSlug(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.start.gg/user/abc123":    "user/abc123",
		"start.gg/user/0a1b2c3d/details":      "user/0a1b2c3d",
		" user/xyz ":                          "user/xyz",
		"https://www.start.gg/tournament/foo": "",
		"Dragon":                              "",
	} {
		if got := profileSlug(in); got != want {
			t.Errorf("profileSlug(%q) = %q, want %q", in, got, want)
		}
	}
}
