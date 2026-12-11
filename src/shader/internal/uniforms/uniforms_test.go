package uniforms

import (
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time       { return c.t }
func (c *clock) step(d time.Duration) { c.t = c.t.Add(d) }
func value(s *State, name string) float32 {
	snap := s.Snapshot()
	for i, n := range snap.Names {
		if n == name {
			return snap.Values[i]
		}
	}
	return -1
}

func TestGlideClampAndAtomicity(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	s := New(c.now)
	if err := s.Set(map[string]float64{"speed": 3}, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if v := value(s, "speed"); v != 1 {
		t.Errorf("at the start of a glide speed = %v, want 1", v)
	}
	c.step(50 * time.Millisecond)
	if v := value(s, "speed"); v != 2 {
		t.Errorf("halfway speed = %v, want 2", v)
	}
	c.step(50 * time.Millisecond)
	if v := value(s, "speed"); v != 3 {
		t.Errorf("after the glide speed = %v, want 3", v)
	}
	if err := s.Set(map[string]float64{"hue": 9}, 0); err != nil || value(s, "hue") != 1 {
		t.Errorf("hue 9 should clamp to 1: %v, %v", err, value(s, "hue"))
	}
	if err := s.Set(map[string]float64{"hue": 0.5, "nope": 1}, 0); err == nil || value(s, "hue") != 1 {
		t.Errorf("a set naming an unknown dial changed something: %v, hue %v", err, value(s, "hue"))
	}
}

func TestDefineAppends(t *testing.T) {
	s := New(nil)
	added, err := s.Define(Dial{Name: "warp", Min: -1, Max: 1, Default: 5})
	if err != nil || !added {
		t.Fatal(added, err)
	}
	names := s.Names()
	if names[len(names)-1] != "warp" || value(s, "warp") != 1 {
		t.Errorf("warp should be last, at its clamped default 1: %v %v", names, value(s, "warp"))
	}
	if added, err := s.Define(Dial{Name: "speed", Min: 0, Max: 0.5}); err != nil || added || value(s, "speed") != 0.5 {
		t.Errorf("redefining speed should keep it in place, clamped: %v %v %v", added, err, value(s, "speed"))
	}
	for _, bad := range []Dial{{Name: "iTime", Min: 0, Max: 1}, {Name: "x", Min: 1, Max: 1}} {
		if _, err := s.Define(bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestPauseRewind(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	s := New(c.now)
	c.step(2 * time.Second)
	s.Pause(true)
	c.step(5 * time.Second)
	if got := s.Snapshot().Time; got != 2 {
		t.Errorf("paused iTime = %v, want 2", got)
	}
	s.Pause(false)
	c.step(time.Second)
	if got := s.Snapshot().Time; got != 3 {
		t.Errorf("resumed iTime = %v, want 3", got)
	}
	s.Rewind()
	if got := s.Snapshot().Time; got != 0 {
		t.Errorf("rewound iTime = %v", got)
	}
}

func TestMouse(t *testing.T) {
	var m Mouse
	m.Apply(Pointer{Kind: "move", X: 10, Y: 0}, 100, 2)
	if v := m.Vec(); v != [4]float32{20, 200, 0, 0} {
		t.Errorf("hover: %v", v)
	}
	m.Apply(Pointer{Kind: "down", X: 10, Y: 90}, 100, 2)
	if v := m.Vec(); v != [4]float32{20, 20, 20, 20} {
		t.Errorf("down: %v", v)
	}
	m.Apply(Pointer{Kind: "up", X: 30, Y: 90}, 100, 2)
	if v := m.Vec(); v != [4]float32{60, 20, -20, -20} {
		t.Errorf("up: %v", v)
	}
}
