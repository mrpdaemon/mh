package frontmatter

import (
	"slices"
	"testing"
)

func TestDiff(t *testing.T) {
	with := func(change func(fm *FrontMatter)) *FrontMatter {
		fm := exampleFrontMatter()
		change(fm)
		return fm
	}
	for _, tc := range []struct {
		name      string
		prev, cur *FrontMatter
		want      []string
	}{
		{"both nil", nil, nil, nil},
		{"no change", exampleFrontMatter(), exampleFrontMatter(), nil},
		{"nil prev", nil, exampleFrontMatter(), []string{
			`phase.changed {"from":"","to":"implementing"}`,
			`approval.recorded {"date":"2026-12-18"}`,
			`step.changed {"id":1,"worktree":"mh","from":"","to":"done"}`,
			`step.changed {"id":2,"worktree":"mh-step-2","from":"","to":"in-review"}`,
			`step.changed {"id":3,"worktree":"mh","from":"","to":"todo"}`,
			`waiting.set {"kind":"decision","summary":"retry policy (open decision 2)"}`,
		}},
		{"everything", exampleFrontMatter(), &FrontMatter{
			Phase:    PhaseDelivering,
			Approved: "2026-12-20",
			Steps: []Step{
				{ID: 4, Worktree: "mh", Status: StatusTodo},
				{ID: 2, Worktree: "mh", Status: StatusFixing},
			},
		}, []string{
			`phase.changed {"from":"implementing","to":"delivering"}`,
			`approval.recorded {"date":"2026-12-20"}`,
			`step.changed {"id":4,"worktree":"mh","from":"","to":"todo"}`,
			`step.changed {"id":2,"worktree":"mh","from":"in-review","to":"fixing"}`,
			`step.changed {"id":1,"worktree":"mh","from":"done","to":""}`,
			`step.changed {"id":3,"worktree":"mh","from":"todo","to":""}`,
			`waiting.cleared {}`,
		}},
		{"only title, worktree, needs, order and next", exampleFrontMatter(), with(func(fm *FrontMatter) {
			fm.Steps[0].Title = "x"
			fm.Steps[1].Worktree = "x"
			fm.Steps[2].Needs = nil
			slices.Reverse(fm.Steps)
			fm.Next = "x"
		}), nil},
		{"approval removed", exampleFrontMatter(), with(func(fm *FrontMatter) { fm.Approved = "" }), nil},
		{"same approval after removal", with(func(fm *FrontMatter) { fm.Approved = "" }), exampleFrontMatter(), []string{
			`approval.recorded {"date":"2026-12-18"}`,
		}},
		{"waiting kind", exampleFrontMatter(), with(func(fm *FrontMatter) { fm.Waiting.Kind = WaitingQuestion }), []string{
			`waiting.set {"kind":"question","summary":"retry policy (open decision 2)"}`,
		}},
		{"waiting summary", exampleFrontMatter(), with(func(fm *FrontMatter) { fm.Waiting.Summary = "a <b> & c" }), []string{
			`waiting.set {"kind":"decision","summary":"a <b> & c"}`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evs, err := Diff(tc.prev, tc.cur)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, ev := range evs {
				if ev.Task != "" || ev.Session != "" {
					t.Errorf("%s has task %q, session %q", ev.Type, ev.Task, ev.Session)
				}
				got = append(got, ev.Type+" "+string(ev.Data))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %q\nwant %q", got, tc.want)
			}
		})
	}
}
