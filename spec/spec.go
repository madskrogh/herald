// Package spec holds Herald's spec, so that the code's checks read the same
// files a person reads, from any package. The scenario's harness doesn't
// import it: it reads those files from the checkout, so that none of
// Herald's code is in the scenario run's binary.
package spec

import "embed"

// Files holds the spec's Markdown files: its requirements, the limits table
// and the shape files, such as span-schema.md.
//
//go:embed *.md
var Files embed.FS
