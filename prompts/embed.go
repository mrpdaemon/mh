// Package prompts embeds the prompt sections that `mh role` assembles
// (design §11). Every file is a text/template named by its path in FS.
package prompts

import "embed"

//go:embed shared roles playbooks harness facts
var FS embed.FS
