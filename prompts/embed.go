// Package prompts embeds the prompt sections that `mh role` assembles
// (design §11). Every file is a text/template named by its path in FS. A type's
// own files are in types/<type>/, laid out as the common ones.
package prompts

import "embed"

//go:embed shared roles harness facts types
var FS embed.FS
