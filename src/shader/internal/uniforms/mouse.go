package uniforms

// Pointer is what a pane's view/input reports, in points from the surface's top-left corner.
type Pointer struct {
	Kind string  `json:"kind"` // "move", "down", "up" or "leave"
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
}

// Mouse is one pane's iMouse, ShaderToy's convention in pixels with the origin at the bottom left: xy is the
// pointer, zw where the last press began, and z and w turn negative once the button is released. Unlike ShaderToy,
// xy also follows the pointer while no button is down, so shaders react to hovering.
type Mouse struct {
	x, y, cx, cy float64
	down         bool
}

// Apply records p for a surface h points tall at scale pixels per point.
func (m *Mouse) Apply(p Pointer, h, scale float64) {
	if scale <= 0 {
		scale = 1
	}
	x, y := p.X*scale, (h-p.Y)*scale
	switch p.Kind {
	case "down":
		m.down = true
		m.x, m.y, m.cx, m.cy = x, y, x, y
	case "up":
		m.down = false
		m.x, m.y = x, y
	case "move":
		m.x, m.y = x, y
	case "leave":
		m.down = false
	}
}

// Vec is iMouse.
func (m *Mouse) Vec() [4]float32 {
	z, w := m.cx, m.cy
	if !m.down {
		z, w = -z, -w
	}
	return [4]float32{float32(m.x), float32(m.y), float32(z), float32(w)}
}
