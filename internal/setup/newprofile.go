package setup

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

// NewProfileOptions are the inputs to NewProfile.
type NewProfileOptions struct {
	Name     string
	In       io.Reader
	Out      io.Writer
	Width    int // of the terminal, to fit the table of the roles to; 0 if unknown
	LookPath func(string) (string, error)
}

// NewProfile asks what each role of a new profile runs on, starting from what the default
// profile has, and writes it to the config files. MH_SET doesn't affect it.
func NewProfile(ctx context.Context, o NewProfileOptions) (config.ProfileResult, error) {
	unchanged := func(err error) (config.ProfileResult, error) {
		return config.ProfileResult{}, fmt.Errorf("%w (nothing was changed)", err)
	}
	l, err := config.Load(ctx, config.Options{FilesOnly: true, AllowNoProfile: true})
	if l == nil {
		return unchanged(err)
	}
	if config.CutShort(err) {
		return config.ProfileResult{}, fmt.Errorf("the config wasn't fully checked (nothing was changed):\n%w", err)
	}
	if err != nil {
		return config.ProfileResult{}, fmt.Errorf("invalid config (nothing was changed):\n%w\nfix these, or create the profile with flags: --%s, --role or --from",
			err, strings.Join(config.RoleNames, ", --"))
	}
	if err := l.CheckNewProfileName(o.Name); err != nil {
		return unchanged(err)
	}

	edit := func(ctx context.Context, roles config.RoleOverrides, dryRun bool) (config.ProfileResult, error) {
		return config.EditProfile(ctx, config.ProfileEdit{Name: o.Name, Create: true, Set: toWrite(l, roles), DryRun: dryRun})
	}
	r := &Roles{
		Prompter: Prompter{In: bufio.NewReader(o.In), Out: o.Out},
		LookPath: o.LookPath, Loaded: l, Width: o.Width, Accept: "Enter to create profile " + o.Name,
		Check: func(ctx context.Context, role string, roles config.RoleOverrides) error {
			_, err := edit(ctx, roles, true)
			return withoutLater(err, role)
		},
	}
	if err := r.Find(ctx); err != nil {
		if ctx.Err() == nil {
			err = fmt.Errorf("%w, then run mh profile new again", err)
		}
		return unchanged(err)
	}
	name, roles := l.DefaultProfile()
	if name == "" {
		if roles, err = r.Propose(ctx); err != nil {
			return unchanged(err)
		}
	}
	if roles, err = r.Ask(ctx, roles); err != nil {
		return unchanged(err)
	}
	return edit(ctx, roles, false)
}

// toWrite returns the keys with which a new profile runs every role on what it has in
// roles, whatever the default profile below it sets: each role's harness, also where it
// follows the coordinator's, and an empty value for what only the default profile has.
func toWrite(l *config.Loaded, roles config.RoleOverrides) config.RoleOverrides {
	_, below := l.DefaultProfile()
	set := config.RoleOverrides{}
	for _, role := range config.RoleNames {
		set.Set(role, "harness", cmp.Or(roles[role]["harness"], coordinatorOf(roles)))
		for key := range below[role] {
			if key != "harness" {
				set.Set(role, key, "")
			}
		}
		for key, value := range roles[role] {
			if value != "" {
				set.Set(role, key, value)
			}
		}
	}
	return set
}
