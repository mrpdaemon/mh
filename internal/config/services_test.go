package config_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

const stubServices = `
[services.a]
check = "true"
[services.b]
check = "true"
`

// values returns the shown keys below prefix as "value # source".
func values(l *config.Loaded, prefix string) map[string]string {
	got := map[string]string{}
	for _, v := range l.Values() {
		if strings.HasPrefix(v.Key(), prefix+".") {
			got[v.Key()] = v.TOML() + " # " + filepath.Base(v.Source)
		}
	}
	return got
}

func TestServices(t *testing.T) {
	setup(t, map[string]string{"config.toml": `
[services.a]
check = "test -f a"
[services.b]
check         = "test -f b"
start         = "touch b; sleep 60"
ready_timeout = "3m"
max_parallel  = 0
`})
	l := mustLoad(t, "services.a.max_parallel=4")
	for name, want := range map[string]config.Service{
		"a": {Check: "test -f a", ReadyTimeout: "2m", MaxParallel: 4},
		"b": {Check: "test -f b", Start: "touch b; sleep 60", ReadyTimeout: "3m"},
	} {
		if got := l.Config.Services[name]; got == nil || *got != want {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
	if got := mustLoad(t).Config.Services["a"].MaxParallel; got != 1 {
		t.Errorf("default max_parallel = %d", got)
	}
	if want := map[string]string{
		"services.a.check":         `"test -f a" # config.toml`,
		"services.a.ready_timeout": `"2m" # default`,
		"services.a.max_parallel":  "4 # --set",
		"services.b.check":         `"test -f b" # config.toml`,
		"services.b.start":         `"touch b; sleep 60" # config.toml`,
		"services.b.ready_timeout": `"3m" # config.toml`,
		"services.b.max_parallel":  "0 # config.toml",
	}; !maps.Equal(values(l, "services"), want) {
		t.Errorf("values = %q", values(l, "services"))
	}
	if len(l.Warnings) != 0 {
		t.Errorf("warnings: %v", l.Warnings)
	}
}

func TestModelAliasLayers(t *testing.T) {
	const (
		str      = "[models]\nm = \"one\"\n"
		table    = "[models]\nm = {id = \"one\", needs = [\"a\"]}\n"
		header   = "[models.m]\nid = \"one\"\nneeds = [\"a\"]\n"
		id       = "[models.m]\nid = \"two\"\n"
		needs    = "[models]\nm.needs = [\"b\"]\n"
		strTwo   = "[models]\nm = \"two\"\n"
		tableTwo = "[models]\nm = {id = \"two\", needs = [\"b\"]}\n"
	)
	for _, tt := range []struct {
		name, first, second string
		set                 string
		id                  string
		needs               []string
		want                map[string]string
	}{
		{"string", str, "", "", "one", nil, map[string]string{"models.m": `"one" # config.toml`}},
		{"inline table", table, "", "", "one", []string{"a"},
			map[string]string{"models.m.id": `"one" # config.toml`, "models.m.needs": `["a"] # config.toml`}},
		{"table header", header, "", "", "one", []string{"a"},
			map[string]string{"models.m.id": `"one" # config.toml`, "models.m.needs": `["a"] # config.toml`}},
		{"table without needs", id, "", "", "two", nil, map[string]string{"models.m.id": `"two" # config.toml`}},
		{"string over string", str, strTwo, "", "two", nil, map[string]string{"models.m": `"two" # z.toml`}},
		{"string over table", table, strTwo, "", "two", nil, map[string]string{"models.m": `"two" # z.toml`}},
		{"table over string", str, tableTwo, "", "two", []string{"b"},
			map[string]string{"models.m.id": `"two" # z.toml`, "models.m.needs": `["b"] # z.toml`}},
		{"id over table", table, id, "", "two", []string{"a"},
			map[string]string{"models.m.id": `"two" # z.toml`, "models.m.needs": `["a"] # config.toml`}},
		{"needs over table", header, needs, "", "one", []string{"b"},
			map[string]string{"models.m.id": `"one" # config.toml`, "models.m.needs": `["b"] # z.toml`}},
		{"set over string", str, "", "models.m=x = 1", "x = 1", nil, map[string]string{"models.m": `"x = 1" # --set`}},
		{"set over table", table, "", "models.m=two", "two", nil, map[string]string{"models.m": `"two" # --set`}},
		{"set id", table, "", "models.m.id=two", "two", []string{"a"},
			map[string]string{"models.m.id": `"two" # --set`, "models.m.needs": `["a"] # config.toml`}},
		{"set needs", table, "", `models.m.needs=["b", "a"]`, "one", []string{"b", "a"},
			map[string]string{"models.m.id": `"one" # config.toml`, "models.m.needs": `["b", "a"] # --set`}},
		{"clear needs", table, "", "models.m.needs=[]", "one", nil,
			map[string]string{"models.m.id": `"one" # config.toml`, "models.m.needs": `[] # --set`}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setup(t, map[string]string{"config.toml": tt.first + stubServices, "config.d/z.toml": tt.second})
			var sets []string
			if tt.set != "" {
				sets = []string{tt.set}
			}
			l := mustLoad(t, sets...)
			if got := l.Config.Models["m"]; got.ID != tt.id || !slices.Equal(got.Needs, tt.needs) || l.Config.ResolveModel("m") != tt.id {
				t.Errorf("m = %+v, want %q needing %q", got, tt.id, tt.needs)
			}
			got := values(l, "models")
			delete(got, "models.strongest")
			delete(got, "models.reviewer")
			if !maps.Equal(got, tt.want) {
				t.Errorf("values = %q\nwant %q", got, tt.want)
			}
			if len(l.Warnings) != 0 {
				t.Errorf("warnings: %v", l.Warnings)
			}

			// What mh prints is read back as the same config.
			var b bytes.Buffer
			if err := l.WriteTOML(&b); err != nil {
				t.Fatal(err)
			}
			setup(t, map[string]string{"config.toml": b.String()})
			if again := mustLoad(t); !reflect.DeepEqual(again.Config.Models, l.Config.Models) {
				t.Errorf("read back as %+v, want %+v", again.Config.Models, l.Config.Models)
			}
		})
	}
}

// Without services, needs and alias tables, nothing about them is printed.
func TestShowWithoutServices(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[models]\nfast = \"haiku\"\n"})
	l := mustLoad(t)
	var text, js bytes.Buffer
	if err := errors.Join(l.WriteTOML(&text), l.WriteJSON(&js)); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"services", "needs"} {
		if strings.Contains(text.String(), s) || strings.Contains(js.String(), s) {
			t.Errorf("%s in\n%s\n%s", s, text.String(), js.String())
		}
	}
	if !strings.Contains(text.String(), "\n[models]\nfast = \"haiku\"  # ") {
		t.Errorf("TOML:\n%s", text.String())
	}
	var j struct {
		Config struct{ Models map[string]any }
	}
	if err := json.Unmarshal(js.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"fast": "haiku", "reviewer": "", "strongest": "opus"}; !maps.Equal(j.Config.Models, want) {
		t.Errorf("JSON models = %v", j.Config.Models)
	}
}

func TestShowAliasTableJSON(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[models]\nm = {id = \"one\", needs = [\"a\"]}\n" + stubServices})
	var b bytes.Buffer
	if err := mustLoad(t).WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var j struct {
		Config struct {
			Models   map[string]any
			Services map[string]map[string]any
		}
		Sources map[string]string
	}
	if err := json.Unmarshal(b.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"id": "one", "needs": []any{"a"}}; !reflect.DeepEqual(j.Config.Models["m"], want) {
		t.Errorf("m = %v", j.Config.Models["m"])
	}
	if s := j.Config.Services["a"]; s["check"] != "true" || s["max_parallel"] != 1.0 || j.Sources["services.a.max_parallel"] != "default" {
		t.Errorf("json = %s", b.String())
	}
}

func TestUnknownAliasKeysWarn(t *testing.T) {
	e := setup(t, map[string]string{"config.toml": `
[models]
inline = {id = "x", need = ["a"]}
[models."my.model"]
id = "y"
ID = "z"
[models."my.model".extra]
deep = 1
[services.a]
check = "true"
parallel = 2
`})
	l := mustLoad(t, "models.inline.nope=1")
	want := []config.Warning{
		{Key: "services.a.parallel", Text: e.ConfigFile + ": unknown key services.a.parallel"},
		{Key: "models.inline.need", Text: e.ConfigFile + ": unknown key models.inline.need"},
		{Key: `models."my.model".ID`, Text: e.ConfigFile + `: unknown key models."my.model".ID`},
		{Key: `models."my.model".extra`, Text: e.ConfigFile + `: unknown key models."my.model".extra`},
		{Key: "models.inline.nope", Text: "--set: unknown key models.inline.nope"},
	}
	if !slices.Equal(l.Warnings, want) {
		t.Errorf("warnings = %+v\nwant %+v", l.Warnings, want)
	}
}

func TestServiceErrors(t *testing.T) {
	for _, tt := range []struct{ name, text, want string }{
		{"no check", "[services.x]\nstart = \"x\"\n", "services.x.check (from default): must not be empty"},
		{"blank check", "[services.x]\ncheck = \" \"\n", "services.x.check (from FILE): must not be empty"},
		{"dot in name", "[services.\"x.y\"]\ncheck = \"true\"\n", `services."x.y" (from default): invalid service name; use letters, digits, '_' and '-'`},
		{"slash in name", "[services.\"../x\"]\ncheck = \"true\"\n", "invalid service name"},
		{"dash first", "[services.-x]\ncheck = \"true\"\n", "services.-x (from default): invalid service name"},
		{"no duration", "[services.x]\ncheck = \"true\"\nready_timeout = \"soon\"\n", `services.x.ready_timeout (from FILE): "soon" is not a positive duration such as 2m`},
		{"zero duration", "[services.x]\ncheck = \"true\"\nready_timeout = \"0s\"\n", "services.x.ready_timeout (from FILE)"},
		{"negative max_parallel", "[services.x]\ncheck = \"true\"\nmax_parallel = -1\n", "services.x.max_parallel (from FILE): -1 must not be negative; 0 means no limit"},
		{"max_parallel as text", "[services.x]\ncheck = \"true\"\nmax_parallel = \"2\"\n", "services.x.max_parallel"},
		{"not a table", "[services]\nx = \"true\"\n", "FILE"},

		{"alias without id", "[models.x]\nneeds = [\"a\"]\n", "models.x.id (from default): must be set when the alias is a table"},
		{"empty alias table", "[models.x]\n", "models.x.id (from default): must be set when the alias is a table"},
		{"alias needs", "[models.x]\nid = \"x\"\nneeds = [\"a\", \"nope\"]\n", `models.x.needs (from FILE): no service named "nope"`},
		{"harness needs", "[harnesses.fake]\nneeds = [\"nope\"]\n", `harnesses.fake.needs (from FILE): no service named "nope"`},
		{"needs on a string in a lower layer", "[models.strongest]\nneeds = [\"a\"]\n", "models.strongest.id (from default): must be set"},

		{"alias as a number", "[models]\nx = 1\n", "a model alias must be a string, or a table with id and needs"},
		{"alias as an array", "[models]\nx = [\"a\"]\n", "a model alias must be a string, or a table with id and needs"},
		{"alias as an array of tables", "[[models.x]]\nid = \"a\"\n", "a model alias must be a string, or a table with id and needs"},
		{"id as a number", "[models.x]\nid = 1\n", "id must be a string"},
		{"needs as a string", "[models.x]\nid = \"x\"\nneeds = \"a\"\n", "needs must be an array of strings"},
		{"needs with a number", "[models.x]\nid = \"x\"\nneeds = [\"a\", 1]\n", "needs must be an array of strings"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t, map[string]string{"config.toml": tt.text + stubServices})
			loadErr(t, strings.ReplaceAll(tt.want, "FILE", e.ConfigFile))
		})
	}

	setup(t, map[string]string{"config.toml": stubServices})
	loadErr(t, "--set services.a: is a table; set its keys instead", "services.a=x")
	loadErr(t, "is not a valid array of strings", "models.x.needs=a")
	loadErr(t, "models.strongest.id is not a table", "models.strongest.id.x=a")
	loadErr(t, "models.strongest.id (from default): must be set", `models.strongest.needs=["a"]`)

	// The model of an alias table is traced to the layer that has its ID.
	loadErr(t, `(roles.builder.model = "strongest" from default; models.strongest.id = "gpt-9" from --set; `, "models.strongest.id=gpt-9")
}

func TestNeeds(t *testing.T) {
	setup(t, map[string]string{"config.toml": `
[models]
strongest = "opus"
builder   = {id = "sonnet", needs = ["c", "a", "c"]}
explorer  = {id = "haiku", needs = ["b"]}
local     = {id = "x/y", needs = ["d"]}
default   = {id = "", needs = ["d"]}
[harnesses.claude-code]
needs = ["b"]
[roles.explorer]
model = "explorer"
[services]
a.check = "true"
b.check = "true"
c.check = "true"
d.check = "true"
`})
	l := mustLoad(t, "roles.reviewer.model=default")
	c := l.Config
	for _, tt := range []struct {
		harness, model string
		want           []string
	}{
		{"claude-code", "builder", []string{"a", "b", "c"}},
		{"claude-code", "explorer", []string{"b"}},
		{"claude-code", "strongest", []string{"b"}},
		{"claude-code", "", []string{"b"}},
		{"agy", "local", []string{"d"}},
		{"agy", "default", []string{"d"}},
		{"agy", "x/y", nil}, // without the alias, a model has no needs
		{"agy", "strongest", nil},
		{"nope", "nope", nil},
	} {
		if got := c.Needs(tt.harness, tt.model); !slices.Equal(got, tt.want) {
			t.Errorf("Needs(%q, %q) = %q, want %q", tt.harness, tt.model, got, tt.want)
		}
	}
	if got := c.Models["builder"].Needs; !slices.Equal(got, []string{"c", "a", "c"}) {
		t.Errorf("Needs changed the config: %q", got)
	}
	if got := c.ResolveModel(c.Roles.Reviewer.Model); got != "" {
		t.Errorf("reviewer model = %q, want the harness's own", got)
	}

	// The reviewer's service isn't the coordinator's.
	if got := l.CoordinatorNeeds(); !slices.Equal(got, []string{"b"}) {
		t.Errorf("CoordinatorNeeds() = %q", got)
	}
	if got := mustLoad(t, "roles.builder.model=builder").CoordinatorNeeds(); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("CoordinatorNeeds() with the builder's = %q", got)
	}
	if got := mustLoad(t, "roles.builder.model=builder", "harnesses.claude-code.needs=[]").CoordinatorNeeds(); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("CoordinatorNeeds() without the harness's = %q", got)
	}
	setup(t, nil)
	if got := mustLoad(t).CoordinatorNeeds(); len(got) != 0 {
		t.Errorf("CoordinatorNeeds() by default = %q", got)
	}
}

// Which roles' needs a coordinator's launch covers depends on how they run.
func TestCoordinatorNeedsByRunMode(t *testing.T) {
	const cfg = `
[services]
c.check = "true"
b.check = "true"
e.check = "true"
r.check = "true"
cc.check = "true"
fake.check = "true"
[models]
coordinator = {id = "opus", needs = ["c"]}
builder     = {id = "sonnet", needs = ["b"]}
explorer    = {id = "haiku", needs = ["e"]}
rev         = {id = "opus", needs = ["r"]}
[harnesses]
claude-code.needs = ["cc"]
fake.needs = ["fake"]
[roles]
coordinator.model = "coordinator"
builder.model = "builder"
explorer.model = "explorer"
reviewer = {harness = "fake", model = "rev"}
`
	for _, tt := range []struct {
		name    string
		sets    []string
		pending bool // with AllowPending
		want    []string
	}{
		{"the reviewer as a process", nil, false, []string{"b", "c", "cc", "e"}},
		{"in the coordinator's harness, but still a process", []string{"roles.reviewer.harness="}, false, []string{"b", "c", "cc", "e"}},
		{"the reviewer as a subagent", []string{"roles.reviewer.harness="}, true, []string{"b", "c", "cc", "e", "r"}},
		{"the reviewer as a process by run_as", []string{"roles.reviewer.harness=", "roles.reviewer.run_as=process"}, true, []string{"b", "c", "cc", "e"}},
		{"the builder in another harness", []string{"roles.builder.harness=fake"}, false, []string{"c", "cc", "e"}},
		{"the explorer as a process by run_as", []string{"roles.explorer.run_as=process", "roles.explorer.harness=fake"}, false, []string{"b", "c", "cc"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.pending {
				t.Cleanup(config.AllowPending())
			}
			setup(t, map[string]string{"config.toml": cfg})
			if got := mustLoad(t, tt.sets...).CoordinatorNeeds(); !slices.Equal(got, tt.want) {
				t.Errorf("CoordinatorNeeds() = %q, want %q", got, tt.want)
			}
		})
	}
}

// A model that's reset leaves the needs of its alias behind.
func TestResetModelsHaveNoNeeds(t *testing.T) {
	const cfg = stubServices + `
[models]
strongest = {id = "opus", needs = ["a"]}
reviewer  = {id = "x", needs = ["b"]}
`
	for _, tt := range []struct {
		name, config, more    string
		task                  overrides
		sets                  []string
		coordinator, reviewer []string
		model                 string // the reviewer's, resolved
	}{
		{name: "no reset", coordinator: []string{"a"}, reviewer: []string{"b"}, model: "x"},
		{name: "a coordinator's harness in config.d", more: "roles.coordinator.harness = 'agy'", reviewer: []string{"b"}, model: "x"},
		{name: "a coordinator's harness in a task", task: overrides{"coordinator": {"harness": "agy"}}, reviewer: []string{"b"}, model: "x"},
		{name: "a reviewer's harness in config.d", more: "roles.reviewer.harness = 'fake'", coordinator: []string{"a"}},
		{name: "a reviewer's harness in a task", task: overrides{"reviewer": {"harness": "fake"}}, coordinator: []string{"a"}},
		{name: "a reviewer that follows a task's coordinator", config: "roles.reviewer.harness = ''", task: overrides{"coordinator": {"harness": "agy"}}},

		// models.reviewer is kept if its model was chosen for the new harness.
		{name: "models.reviewer with an id", more: "roles.reviewer.harness = 'fake'\nmodels.reviewer = {id = 'y', needs = ['a']}",
			coordinator: []string{"a"}, reviewer: []string{"a"}, model: "y"},
		{name: "models.reviewer as a string", more: "roles.reviewer.harness = 'fake'\nmodels.reviewer = 'y'", coordinator: []string{"a"}, model: "y"},
		{name: "models.reviewer with only needs", more: "roles.reviewer.harness = 'fake'\nmodels.reviewer.needs = ['a']", coordinator: []string{"a"}},
		{name: "only needs from --set", more: "roles.reviewer.harness = 'fake'", sets: []string{`models.reviewer.needs=["a"]`}, coordinator: []string{"a"}},
		{name: "an id from --set", more: "roles.reviewer.harness = 'fake'", sets: []string{"models.reviewer.id=y"}, coordinator: []string{"a"}, reviewer: []string{"b"}, model: "y"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setup(t, map[string]string{"config.toml": tt.config + "\n" + cfg, "config.d/z.toml": tt.more})
			l := mustLoad(t, tt.sets...)
			if tt.task != nil {
				l = withTask(t, l, tt.task)
			}
			c := l.Config
			if got := l.CoordinatorNeeds(); !slices.Equal(got, tt.coordinator) {
				t.Errorf("CoordinatorNeeds() = %q, want %q", got, tt.coordinator)
			}
			if got := c.Needs(c.RoleHarness("reviewer"), c.Roles.Reviewer.Model); !slices.Equal(got, tt.reviewer) {
				t.Errorf("the reviewer needs %q, want %q", got, tt.reviewer)
			}
			if got := c.ResolveModel(c.Roles.Reviewer.Model); got != tt.model {
				t.Errorf("the reviewer runs on %q, want %q", got, tt.model)
			}
		})
	}
}
