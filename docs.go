// Package newsfeed embeds the user guide and changelog from the repository root so
// the app can serve them at /docs (the files stay readable on GitHub too).
package newsfeed

import _ "embed"

// Guide is docs/guide.md.
//
//go:embed docs/guide.md
var Guide string

// Changelog is CHANGELOG.md.
//
//go:embed CHANGELOG.md
var Changelog string
