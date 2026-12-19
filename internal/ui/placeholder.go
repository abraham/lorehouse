// SPDX-License-Identifier: MIT

//go:build !embedui

package ui

import (
	"embed"
	"io/fs"
)

//go:embed placeholder
var placeholder embed.FS

// Embedded reports whether the real SPA build is compiled in.
const Embedded = false

// FS returns the placeholder page, so the module builds and tests without Node.
func FS() fs.FS {
	sub, err := fs.Sub(placeholder, "placeholder")
	if err != nil {
		panic(err)
	}
	return sub
}
