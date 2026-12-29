package modellist_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/modellist"
)

// All that agy 1.6.5 lists.
const agyAllModels = "gemini-4-neon-high\tGemini Neon (High)\n" +
	"gemini-4-neon-xhigh\tGemini Neon (XHigh)\n" +
	"gemini-4-neon-medium\tGemini Neon (Medium)\n" +
	"gemini-4-neon-low\tGemini Neon (Low)\n" +
	"gemini-4-carbon-medium\tGemini Carbon (Medium)\n" +
	"gemini-4-carbon-high\tGemini Carbon (High)\n" +
	"gemini-4-carbon-low\tGemini Carbon (Low)\n" +
	"gemini-helium-high\tGemini Helium (High)\n" +
	"gemini-helium-xhigh\tGemini Helium (XHigh)\n" +
	"gemini-helium-medium\tGemini Helium (Medium)\n" +
	"gemini-helium-low\tGemini Helium (Low)\n" +
	"gemini-4-hydrogen-high\tGemini Hydrogen (High)\n" +
	"gemini-4-hydrogen-xhigh\tGemini Hydrogen (XHigh)\n" +
	"gemini-4-hydrogen-medium\tGemini Hydrogen (Medium)\n" +
	"gemini-4-hydrogen-low\tGemini Hydrogen (Low)\n" +
	"gemini-pro-orchestrator-neon\tOrchestrator (Neon)\n" +
	"gemini-pro-orchestrator\tOrchestrator (Carbon)\n" +
	"claude-opus-5-5-low\tClaude Opus 5.5 (Low)\n" +
	"claude-opus-5-5-medium\tClaude Opus 5.5 (Medium)\n" +
	"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
	"claude-sonnet-5-5-low\tClaude Sonnet 5.5 (Low)\n" +
	"claude-sonnet-5-5-medium\tClaude Sonnet 5.5 (Medium)\n" +
	"claude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)\n"

func TestSplitAgy(t *testing.T) {
	f := setup(t)
	f.prints("agy", "models", agyAllModels, "", "0")
	h := f.harness("agy")
	read, err := modellist.Read(context.Background(), h, f.options())
	if err != nil {
		t.Fatal(err)
	}
	before := slices.Clone(read)
	model := func(id, name string, efforts []string, listed ...string) modellist.Model {
		for i, effort := range listed {
			listed[i] = id + "-" + effort
		}
		if len(listed) == 0 {
			listed = []string{id}
		}
		return modellist.Model{ID: id, Name: name, Efforts: efforts, Listed: listed}
	}
	three, four := []string{"low", "medium", "high"}, []string{"low", "medium", "high", "xhigh"}
	want := []modellist.Model{
		model("gemini-4-neon", "Gemini Neon", four, "high", "xhigh", "medium", "low"),
		model("gemini-4-carbon", "Gemini Carbon", three, "medium", "high", "low"),
		model("gemini-helium", "Gemini Helium", four, "high", "xhigh", "medium", "low"),
		model("gemini-4-hydrogen", "Gemini Hydrogen", four, "high", "xhigh", "medium", "low"),
		model("gemini-pro-orchestrator-neon", "Orchestrator (Neon)", nil),
		model("gemini-pro-orchestrator", "Orchestrator (Carbon)", nil),
		model("claude-opus-5-5", "Claude Opus 5.5", three, "low", "medium", "high"),
		model("claude-sonnet-5-5", "Claude Sonnet 5.5", three, "low", "medium", "high"),
	}
	got := modellist.Split(h.Models, read)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if !reflect.DeepEqual(read, before) {
		t.Errorf("Split changed its argument to %+v", read)
	}
	for _, m := range got {
		if found := modellist.Find(h.Models, read, m.ID, ""); !slices.Equal(found.Efforts, m.Efforts) {
			t.Errorf("%s: Find has the efforts %v, Split %v", m.ID, found.Efforts, m.Efforts)
		}
	}
}

func TestSplit(t *testing.T) {
	list := func(suffixes ...string) *config.ModelList { return &config.ModelList{EffortSuffixes: suffixes} }
	for _, c := range []struct {
		name         string
		list         *config.ModelList
		models, want []modellist.Model
	}{
		{"no suffixes", list(),
			[]modellist.Model{{ID: "a-high", Name: "A (High)"}, {ID: "a-low", Efforts: []string{"x"}}},
			[]modellist.Model{{ID: "a-high", Name: "A (High)"}, {ID: "a-low", Efforts: []string{"x"}}}},
		{"apart in the list", list("low", "high"),
			[]modellist.Model{{ID: "a-high"}, {ID: "b-low"}, {ID: "a-low"}},
			[]modellist.Model{{ID: "a", Efforts: []string{"low", "high"}, Listed: []string{"a-high", "a-low"}},
				{ID: "b", Efforts: []string{"low"}, Listed: []string{"b-low"}}}},
		{"also without an effort", list("low", "high"),
			[]modellist.Model{{ID: "a-high", Name: "A (High)"}, {ID: "a", Name: "A, plain"}},
			[]modellist.Model{{ID: "a", Name: "A", Efforts: []string{"high"}, Listed: []string{"a-high", "a"}}}},
		{"first without an effort", list("low", "high"),
			[]modellist.Model{{ID: "a", Name: "A, plain"}, {ID: "a-high", Name: "A (High)"}},
			[]modellist.Model{{ID: "a", Name: "A, plain", Efforts: []string{"high"}, Listed: []string{"a", "a-high"}}}},
		{"the list's own efforts", list("low", "high"),
			[]modellist.Model{{ID: "a", Efforts: []string{"x"}}, {ID: "b-low", Efforts: []string{"x"}}},
			[]modellist.Model{{ID: "a", Efforts: []string{"x"}, Listed: []string{"a"}},
				{ID: "b", Efforts: []string{"low"}, Listed: []string{"b-low"}}}},
		{"names", list("low", "high"),
			[]modellist.Model{{ID: "a-low", Name: "A (LOW)"}, {ID: "b-low", Name: "B (High)"}, {ID: "c-low", Name: "C low"}, {ID: "d-low", Name: "D (New) (Low)"}},
			[]modellist.Model{{ID: "a", Name: "A", Efforts: []string{"low"}, Listed: []string{"a-low"}},
				{ID: "b", Name: "B (High)", Efforts: []string{"low"}, Listed: []string{"b-low"}},
				{ID: "c", Name: "C low", Efforts: []string{"low"}, Listed: []string{"c-low"}},
				{ID: "d", Name: "D (New)", Efforts: []string{"low"}, Listed: []string{"d-low"}}}},
		{"the longest suffix", list("high", "very-high"),
			[]modellist.Model{{ID: "a-very-high"}, {ID: "a-high"}},
			[]modellist.Model{{ID: "a", Efforts: []string{"high", "very-high"}, Listed: []string{"a-very-high", "a-high"}}}},
		{"listed twice", list("low"),
			[]modellist.Model{{ID: "a-low"}, {ID: "a-low"}},
			[]modellist.Model{{ID: "a", Efforts: []string{"low"}, Listed: []string{"a-low", "a-low"}}}},
		{"only a suffix, or another case", list("low"),
			[]modellist.Model{{ID: "-low"}, {ID: "low"}, {ID: "a-Low"}},
			[]modellist.Model{{ID: "-low", Listed: []string{"-low"}}, {ID: "low", Listed: []string{"low"}}, {ID: "a-Low", Listed: []string{"a-Low"}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := modellist.Split(c.list, c.models); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}
