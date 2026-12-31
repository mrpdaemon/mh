package doctor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/repo"
)

// ghEnv turns off gh's telemetry, which uses the network.
var ghEnv = []string{"GH_TELEMETRY=false"}

// checkGh checks the gh that mh asks about the repos on GitHub. For GitHub trackers, only the
// agents run it, so if nothing else needs it, it just has to be there.
func (c *checker) checkGh(ctx context.Context) {
	var repos, trackers, neededBy []string
	for _, name := range c.repoNames() {
		if c.l.Config.Repos[name].Kind == repo.KindGitHub {
			repos = append(repos, name)
		}
	}
	for _, name := range c.l.Config.TrackerNames() {
		if t, _ := c.l.Config.TrackerNamed(name); t.Kind != config.TrackerGitHub {
			continue
		}
		if name == config.DefaultTracker {
			trackers = append(trackers, "[tracker]")
		} else {
			trackers = append(trackers, "tracker "+name)
		}
	}
	switch len(repos) {
	case 0:
	case 1:
		neededBy = append(neededBy, "the GitHub repo "+repos[0])
	default:
		neededBy = append(neededBy, "the GitHub repos "+list(repos))
	}
	if len(trackers) > 0 {
		neededBy = append(neededBy, "the issues of "+list(trackers))
	}
	if len(neededBy) == 0 {
		return
	}
	t := tool{command: "gh", env: ghEnv, neededBy: enumerate(neededBy), optional: true}
	if len(repos) > 0 {
		t.min = minimumFor("gh")
	}
	f := checkTool(ctx, t)
	c.add(f)
	if len(repos) > 0 && f.Status == OK {
		login := checkGhLogin(ctx, t)
		c.add(login)
		if login.Status == OK { // gh lists its extensions only with a login
			c.checkGhStack(ctx, t)
		}
	}
}

const ghStack = "github/gh-stack"

// checkGhStack checks that the gh stack of the repos that use it is GitHub's:
// other extensions have the same name.
func (c *checker) checkGhStack(ctx context.Context, t tool) {
	var repos []string
	for _, name := range c.repoNames() {
		// On another kind it's a config error, which the extension wouldn't fix.
		if r := c.l.Config.Repos[name]; r.Kind == repo.KindGitHub && r.Stacking == config.StackingGhStack {
			repos = append(repos, name)
		}
	}
	if len(repos) == 0 {
		return
	}
	f := Finding{Name: "gh stack", Status: Warn, Fix: "run gh extension install " + ghStack}
	defer func() { c.add(f) }()
	out, err := versionOutput(ctx, t, []string{"extension", "list"})
	if err != nil {
		f.Message = fmt.Sprintf("can't tell whether %s is installed: gh extension list failed: %v", ghStack, err)
		f.Fix = "check that gh extension list works"
		return
	}
	neededBy := "; needed by the stacking of " + list(repos)
	f.Message = "the extension " + ghStack + " isn't installed" + neededBy
	for line := range strings.Lines(out) {
		fields := strings.Split(strings.TrimRight(line, "\r\n"), "\t") // command, repo, version
		if len(fields) < 2 || fields[0] != "gh stack" {
			continue
		}
		if strings.EqualFold(fields[1], ghStack) {
			f.Status, f.Message, f.Fix = OK, strings.Join(fields[1:], " "), ""
			return
		}
		f.Message = "it's from " + cmp.Or(fields[1], "a local folder") + ", not " + ghStack + neededBy
		f.Fix = "run gh extension remove stack, then gh extension install " + ghStack // gh doesn't replace it
	}
}

// checkGhLogin looks for a login without asking GitHub whether it still works.
func checkGhLogin(ctx context.Context, t tool) Finding {
	const name = "gh login"
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if os.Getenv(key) != "" {
			return Finding{Name: name, Status: OK, Message: key + " is set"}
		}
	}
	args := []string{"auth", "token", "--no-refresh"} // gh would refresh an expiring token over the network
	// It prints the token, so its output goes nowhere, not even into an error.
	err := runTool(ctx, t, args, nil, nil)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return Finding{Name: name, Status: OK, Message: "gh has a stored login"}
	case errors.As(err, &exit) && exit.Exited():
		return Finding{Name: name, Status: Warn, Message: "gh isn't logged in; needed by " + t.neededBy, Fix: "run gh auth login, or set GH_TOKEN"}
	}
	command := strings.Join(append([]string{t.command}, args...), " ")
	return Finding{
		Name: name, Status: Warn, Fix: "check that " + command + " works; it prints the token",
		Message: fmt.Sprintf("can't tell whether gh is logged in: %s failed: %v", command, err),
	}
}
