package modellist_test

import (
	"reflect"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/modellist"
)

func TestFind(t *testing.T) {
	f := setup(t)
	agy, fx, pi := f.harness("agy").Models, f.harness("fx").Models, f.harness("pi").Models
	agyIDs := []string{"gemini-4-neon-high", "gemini-4-neon-low", "gemini-4-neon-medium", "gemini-pro-orchestrator", "claude-opus-5-5-medium"}
	fxIDs := []string{"anthropic/claude-sonnet-5.6", "zai/glm-5.4", "zai/glm-4.7", "zai/glm-4.7-flash", "example/plain"}
	piIDs := []string{"anthropic/claude-fable-5-2", "anthropic/claude-haiku-4-5", "llama.cpp/example/Local-7B-GGUF"}
	listed := modellist.Match{Listed: true}
	efforts := func(e ...string) modellist.Match { return modellist.Match{Efforts: e} }
	closest := func(ids ...string) modellist.Match { return modellist.Match{Closest: ids} }

	for _, c := range []struct {
		name          string
		list          *config.ModelList
		ids           []string
		model, effort string
		want          modellist.Match
	}{
		{"agy, the full ID", agy, agyIDs, "gemini-4-neon-high", "", listed},
		{"agy, the full ID and an effort", agy, agyIDs, "gemini-4-neon-high", "low", listed},
		{"agy, an ID without an effort", agy, agyIDs, "gemini-pro-orchestrator", "high", listed},
		{"agy, model and effort apart", agy, agyIDs, "gemini-4-neon", "high", listed},
		{"agy, another effort", agy, agyIDs, "gemini-4-neon", "xhigh", efforts("low", "medium", "high")},
		{"agy, no effort", agy, agyIDs, "gemini-4-neon", "", efforts("low", "medium", "high")},
		{"agy, a typo", agy, agyIDs, "gemini-4-noen", "high", closest("gemini-4-neon")},
		{"agy, a typo in a full ID", agy, agyIDs, "gemini-4-noen-low", "", closest("gemini-4-neon-low")},
		{"agy, a full ID with another effort", agy, agyIDs, "gemini-4-neon-xhigh", "", closest("gemini-4-neon-high", "gemini-4-neon-low", "gemini-4-neon-medium")},
		{"agy, a full ID in another case", agy, agyIDs, "Gemini-4-Neon-Medium", "", closest("gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-neon-low")},
		{"agy, another case, with an effort", agy, agyIDs, "Gemini-4-Neon", "high", closest("gemini-4-neon")},
		{"agy, nothing close", agy, agyIDs, "opus", "high", closest()},

		{"fx, listed", fx, fxIDs, "zai/glm-5.4", "high", listed},
		{"fx, in the list's order", fx, fxIDs, "zai/glm-4.4", "", closest("zai/glm-5.4", "zai/glm-4.7")},
		{"fx, nearest first", fx, fxIDs, "zai/glm-4.7-flsh", "", closest("zai/glm-4.7-flash", "zai/glm-4.7")},
		{"fx, without the provider", fx, fxIDs, "claude-sonnet-5.6", "", closest("anthropic/claude-sonnet-5.6")},
		{"fx, without the provider, and a typo", fx, fxIDs, "glm-5.5", "", closest("zai/glm-5.4", "zai/glm-4.7")},
		{"fx, another provider", fx, fxIDs, "openai/plain", "", closest()},
		{"fx, an effort is no suffix", fx, []string{"example/some-high"}, "example/some", "high", closest()},
		{"fx, a short name", fx, []string{"a/one", "a/two", "a/abcdef"}, "onx", "", closest("a/one")},

		{"pi, listed", pi, piIDs, "llama.cpp/example/Local-7B-GGUF", "", listed},
		{"pi, another case", pi, piIDs, "Anthropic/Claude-Haiku-4-5", "", closest("anthropic/claude-haiku-4-5", "anthropic/claude-fable-5-2")},
		{"pi, without the provider", pi, piIDs, "claude-fable-5-2", "high", closest("anthropic/claude-fable-5-2")},
		{"pi, nothing close", pi, piIDs, "server=http://127.0.0.1:8080/example/Local-7B-GGUF", "", closest()},

		{"at most three", fx, []string{"a/m5", "a/m123", "a/m12", "a/m1", "a/m2"}, "a/m", "", closest("a/m5", "a/m1", "a/m2")},
		{"the longest suffix", &config.ModelList{EffortSuffixes: []string{"high", "very-high"}}, []string{"model-very-high"}, "modek", "", closest("model")},
	} {
		t.Run(c.name, func(t *testing.T) {
			var models []modellist.Model
			for _, id := range c.ids {
				models = append(models, modellist.Model{ID: id})
			}
			if got := modellist.Find(c.list, models, c.model, c.effort); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}
