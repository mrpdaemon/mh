// Package adapters embeds the built-in headless harness definitions
// (design §13.2), loaded as part of the built-in config defaults.
package adapters

import "embed"

//go:embed *.toml
var FS embed.FS
