package harness

import "testing"

func TestInitialPrompt(t *testing.T) {
	for source, want := range map[string]string{
		"":                          "/cmd",
		" \t\n":                     "/cmd",
		"ABC-12":                    "/cmd ABC-12",
		"  ABC-12 it's\turgent\n":   "/cmd ABC-12 it's urgent",
		"say \"hi\"; $(x)\r\n\x1b[": "/cmd say \"hi\"; $(x)   [",
	} {
		if got := InitialPrompt("/cmd", source); got != want {
			t.Errorf("InitialPrompt(%q) = %q, want %q", source, got, want)
		}
	}
}
