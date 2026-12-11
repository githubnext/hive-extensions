// Package render draws shader panes. Presenter is the GPU side: on macOS it compiles Metal programs and renders each
// pane into a global BGRA IOSurface, then hands the surface to Hive (presenter_darwin.go). Elsewhere it is a stub
// that compiles and draws nothing. Engine, the frame loop, is portable and runs every Presenter call on one locked
// OS thread.
package render

import "errors"

// Surfaces is the part of Hive's extension API (1.8) that shows a GPU surface in a "surface" block: after drawing
// a frame into a global BGRA IOSurface, PresentIOSurface hands Hive its id; ClearSurface takes the picture away.
// Hive looks the surface up itself (no pixels are copied) and cleans up on clear or when the extension exits.
type Surfaces interface {
	PresentIOSurface(key string, id uint32)
	ClearSurface(key string)
}

// Size is a pane's size in pixels.
type Size struct {
	W int `json:"width"`
	H int `json:"height"`
}

// Draw is one pane's frame: the program to run and the uniforms to give it.
type Draw struct {
	Key      string
	Shader   string
	Size     Size
	Uniforms []byte
}

// Presenter compiles shader programs and draws frames into the surfaces Hive shows.
type Presenter interface {
	// Compile builds the program for a shader name from complete MSL, replacing any built before. On error the
	// previous program, if any, stays in use. The error is Metal's compiler output.
	Compile(name, source string) error
	// Present draws every pane, waits for the GPU, then presents each pane's surface. errs[i] is draws[i]'s.
	Present(draws []Draw) (errs []error)
	// Clear stops showing a pane and frees its surfaces.
	Clear(key string)
	// Close frees everything.
	Close()
}

// ErrUnsupported is what the stub Presenter returns: there is no Metal on this platform.
var ErrUnsupported = errors.New("metal rendering needs macOS")

// MaxSide bounds a surface side in pixels (Metal's 2D texture limit on Apple GPUs).
const MaxSide = 8192

// Clamp keeps a size drawable: at least 1×1, at most MaxSide on a side.
func (s Size) Clamp() Size {
	c := func(v int) int { return min(max(v, 1), MaxSide) }
	return Size{c(s.W), c(s.H)}
}
