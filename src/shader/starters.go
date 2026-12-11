// Package shaderext holds the files the shader extension ships beside its program.
package shaderext

import (
	"embed"
	"io/fs"
)

//go:embed shaders/*.metal
var starters embed.FS

// Starters are the starter shaders, name.metal at the root.
func Starters() fs.FS {
	sub, err := fs.Sub(starters, "shaders")
	if err != nil {
		panic(err)
	}
	return sub
}
