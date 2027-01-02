package repo

import "testing"

func TestParseRemote(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/acme/app.git":        "acme/app",
		"https://github.com/acme/app":            "acme/app",
		"https://github.com/acme/app/":           "acme/app",
		"https://user@example.com:8443/acme/app": "acme/app",
		"ssh://git@github.com:22/acme/app.git":   "acme/app",
		"git@github.com:acme/app.git":            "acme/app",
		"work-alias:acme/app":                    "acme/app",
		"git@github.com:/acme/app.git":           "acme/app",
		"file:///srv/git/acme/app.git":           "acme/app",
		"/tmp/x/acme/app.git":                    "acme/app",
		"../acme/app.with.dots.git":              "acme/app.with.dots",
		"https://github.com/app":                 "",
		"git@github.com:app.git":                 "",
		"../app":                                 "",
		"/app.git":                               "",
		"/acme/.git":                             "",
		"https://bad host/%zz":                   "",
		"":                                       "",
	} {
		s, ok := ParseRemote(remote)
		if ok != (want != "") || ok && s.String() != want {
			t.Errorf("ParseRemote(%q) = %v, %v; want %q", remote, s, ok, want)
		}
	}
}
