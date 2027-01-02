// Package initrun runs a repo's init steps in a new task worktree (design
// §8.2). task new, add-repo, add-worktree and repo init all go through Run.
package initrun

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
)

// Spec describes one init run.
type Spec struct {
	Repo         string
	MainCheckout string
	Worktree     string // the new worktree's folder, a direct child of TaskDir
	Task         string // the task's full name
	TaskDir      string
	Log          string   // appended to; the caller owns the naming
	Commands     []string // repos.<name>.init
	Hook         string   // {hooks_dir}/init-<name>; runs if executable and Commands is empty
	Stdin        io.Reader
	Out          io.Writer // the terminal; the log gets a copy
}

// NewSpec fills in the repo's part of a Spec from the config. The caller sets
// the task fields, Log, Stdin and Out.
func NewSpec(c *config.Config, repo, worktree string) (Spec, error) {
	r := c.Repos[repo]
	if r == nil {
		return Spec{}, fmt.Errorf("no repo named %q", repo)
	}
	return Spec{
		Repo:         repo,
		MainCheckout: r.Path,
		Worktree:     worktree,
		Commands:     r.Init,
		Hook:         filepath.Join(c.Paths.HooksDir, "init-"+repo),
	}, nil
}

// Error is an init step that ran and failed. Callers record "<repo> (init)" as
// failed and show Hint. Run returns plain errors when nothing ran.
type Error struct {
	Repo, Worktree, Log string
	Err                 error
}

func (e *Error) Error() string {
	return fmt.Sprintf("init for %s in %s failed: %v (log: %s)", e.Repo, e.Worktree, e.Err, e.Log)
}

func (e *Error) Unwrap() error { return e.Err }

// Hint tells the user how to re-run init by hand.
func (e *Error) Hint() string { return "cd " + e.Worktree + " && mh repo init" }

// Run checks the guards, then runs the init commands or the hook from the
// worktree's top level, streaming output to s.Out and appending it to the log.
func Run(ctx context.Context, s Spec) error {
	if s.Log == "" {
		return fmt.Errorf("init for %s: no log path", s.Repo)
	}
	top, err := checkGuards(ctx, s)
	if err != nil {
		return fmt.Errorf("init for %s: %w", s.Repo, err)
	}
	hook := isExecutable(s.Hook)
	if len(s.Commands) > 0 && hook {
		return fmt.Errorf("both repos.%s.init and the hook %s are defined; keep one", s.Repo, s.Hook)
	}

	if err := os.MkdirAll(filepath.Dir(s.Log), 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(s.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer logFile.Close()
	fmt.Fprintf(logFile, "== %s init %s in %s\n", time.Now().Format(time.RFC3339), s.Repo, top)
	out := io.Writer(logFile)
	if s.Out != nil {
		out = io.MultiWriter(s.Out, logFile)
	}

	var steps [][]string
	for _, c := range s.Commands {
		steps = append(steps, []string{"sh", "-c", c})
	}
	switch {
	case hook:
		steps = append(steps, []string{s.Hook})
	case len(s.Commands) == 0:
		if fileExists(s.Hook) {
			fmt.Fprintf(out, "%s: hook %s is not executable; skipped\n", s.Repo, s.Hook)
		}
		fmt.Fprintf(out, "%s: no init steps\n", s.Repo)
		fmt.Fprintf(logFile, "== done\n")
		return nil
	}

	env := os.Environ()
	if gitx.HooksOff(env) { // mh runs under an agent of a review, which never has an init of its own
		env = gitx.StripConfig(env)
	}
	env = append(env,
		"MH_REPO="+s.Repo,
		"MH_MAIN_CHECKOUT="+s.MainCheckout,
		"MH_WORKTREE="+top,
		"MH_TASK="+s.Task,
		"MH_TASK_DIR="+s.TaskDir,
		"PWD="+top,
	)
	for _, argv := range steps {
		fmt.Fprintf(out, "$ %s\n", display(argv))
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir = top
		cmd.Env = env
		cmd.Stdin = s.Stdin
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(logFile, "== failed: %v\n", err)
			return &Error{Repo: s.Repo, Worktree: s.Worktree, Log: s.Log, Err: fmt.Errorf("%s: %w", display(argv), err)}
		}
	}
	fmt.Fprintf(logFile, "== done\n")
	return nil
}

// checkGuards makes sure the worktree belongs to the repo's main checkout and
// isn't the main checkout itself. It returns the worktree's top level.
func checkGuards(ctx context.Context, s Spec) (string, error) {
	main, err := filepath.EvalSymlinks(s.MainCheckout)
	if err != nil {
		return "", fmt.Errorf("main checkout: %w", err)
	}
	top, common, err := gitx.TopLevelAndCommonDir(ctx, s.Worktree)
	if err != nil {
		return "", fmt.Errorf("%s is not a git worktree: %w", s.Worktree, err)
	}
	if top, err = filepath.EvalSymlinks(top); err != nil {
		return "", err
	}
	// git can answer differently at the top level than below it, as with core.worktree.
	if at, err := filepath.EvalSymlinks(s.Worktree); err != nil || at != top || common == "" {
		if common, err = gitx.CommonDir(ctx, top); err != nil {
			return "", err
		}
	}
	owner, err := filepath.EvalSymlinks(filepath.Dir(common))
	if err != nil {
		return "", err
	}
	if owner != main {
		return "", fmt.Errorf("%s is a worktree of %s, not of %s's main checkout %s", top, owner, s.Repo, main)
	}
	if top == main {
		return "", fmt.Errorf("refusing to run init in the main checkout %s", main)
	}
	return top, nil
}

func display(argv []string) string {
	if len(argv) == 3 && argv[0] == "sh" && argv[1] == "-c" {
		return argv[2]
	}
	return argv[0]
}

func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
