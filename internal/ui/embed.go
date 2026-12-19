// SPDX-License-Identifier: MIT

//go:build embedui

package ui

import (
	"embed"
	"io/fs"
)

// dist is web/dist, copied here by the Docker build before compiling with -tags embedui.
//
//go:embed all:dist
var dist embed.FS

// Embedded reports whether the real SPA build is compiled in.
const Embedded = true

// FS returns the Vite build output.
func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
