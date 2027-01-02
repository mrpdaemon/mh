package tasktypetest

import (
	"reflect"
	"slices"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

func TestRegister(t *testing.T) {
	t.Run("registered", func(t *testing.T) {
		typ := Register(t)
		if got, ok := tasktype.Get(typ.Name); !ok || got != typ {
			t.Errorf("got %v, %v", got, ok)
		}
	})
	if got := tasktype.All(); len(got) != 2 {
		t.Errorf("%d types after the test", len(got))
	}
}

// TestDiffers keeps the type useful: code that branches on a name shows only where the two differ.
func TestDiffers(t *testing.T) {
	differ := func(survey, dev any) {
		s, d := reflect.ValueOf(survey), reflect.ValueOf(dev)
		for i := range s.NumField() {
			if reflect.DeepEqual(s.Field(i).Interface(), d.Field(i).Interface()) {
				t.Errorf("%s is the same as development's", s.Type().Field(i).Name)
			}
		}
	}
	survey := New()
	differ(*survey, *tasktype.Development)
	differ(survey.Prompts, tasktype.Development.Prompts)
}

// TestRoles is here since config may import tasktype.
func TestRoles(t *testing.T) {
	if got := tasktype.Development.Roles; !slices.Equal(got, config.RoleNames) {
		t.Errorf("development has the roles %q, and the config %q", got, config.RoleNames)
	}
	for _, typ := range []*tasktype.Type{tasktype.Review, New()} {
		for _, r := range typ.Roles {
			if !slices.Contains(config.RoleNames, r) {
				t.Errorf("%s has the unknown role %q", typ.Name, r)
			}
		}
	}
}
