package webui

import "embed"

// Dist contains the built Vue3 dashboard assets embedded into the binary.
//
//go:embed dist
var Dist embed.FS
