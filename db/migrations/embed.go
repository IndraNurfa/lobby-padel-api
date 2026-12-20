// Package migrations embeds the goose SQL files so the migrate role carries
// them in its binary.
package migrations

import "embed"

// FS holds the NNNN_description.sql files. The pattern only matches names that
// start with a digit, so editor or filesystem litter (for example macOS
// "._" companion files) is never embedded.
//
//go:embed [0-9]*.sql
var FS embed.FS
