// Package uniforms is the state every shader pane shares: the clock behind iTime, and the dials (named float
// uniforms such as speed, scale, hue and distortion). Panes read one Snapshot per frame, so all of them see the same
// time and the same dial values.
package uniforms

import (
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/githubnext/hive-extensions/src/shader/internal/msl"
)

// Dial is one named float uniform and the range its slider covers.
type Dial struct {
	Name    string  `json:"name"`
	Label   string  `json:"label,omitempty"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
	Default float64 `json:"default"`
	Value   float64 `json:"value"` // where it is heading (a glide may still be under way)
}

// Defaults are the dials every starter shader reads.
var Defaults = []Dial{
	{Name: "speed", Label: "Speed", Min: 0, Max: 3, Default: 1},
	{Name: "scale", Label: "Scale", Min: 0.2, Max: 3, Default: 1},
	{Name: "hue", Label: "Hue", Min: 0, Max: 1, Default: 0},
	{Name: "distortion", Label: "Distortion", Min: 0, Max: 2, Default: 0.6},
}

// Glide is how long a dial takes to ease to a value an agent sets, so changes read as motion rather than a jump.
const Glide = 350 * time.Millisecond

type dial struct {
	Dial
	from  float64
	start time.Time
	glide time.Duration
}

func (d *dial) at(now time.Time) float64 {
	if d.glide <= 0 {
		return d.Value
	}
	k := float64(now.Sub(d.start)) / float64(d.glide)
	if k >= 1 {
		return d.Value
	}
	if k < 0 {
		k = 0
	}
	k = k * k * (3 - 2*k)
	return d.from + (d.Value-d.from)*k
}

// State is the shared clock and dials. It is safe for concurrent use.
type State struct {
	mu       sync.Mutex
	now      func() time.Time
	epoch    time.Time // iTime is now - epoch while running
	paused   bool
	frozen   float64 // iTime while paused
	dials    []*dial
	onChange []func()
}

// New is a State with the default dials, its clock started. now is the time source (time.Now when nil).
func New(now func() time.Time) *State {
	if now == nil {
		now = time.Now
	}
	s := &State{now: now, epoch: now()}
	for _, d := range Defaults {
		d.Value = d.Default
		s.dials = append(s.dials, &dial{Dial: d})
	}
	return s
}

// OnChange registers f to run (without the lock held) after any dial or clock change.
func (s *State) OnChange(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onChange = append(s.onChange, f)
}

func (s *State) changed() {
	s.mu.Lock()
	fs := slices.Clone(s.onChange)
	s.mu.Unlock()
	for _, f := range fs {
		f()
	}
}

// Snapshot is the state one frame reads.
type Snapshot struct {
	Time   float64
	Paused bool
	Names  []string
	Values []float32
}

// Snapshot is the clock and every dial's current (possibly mid-glide) value.
func (s *State) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	snap := Snapshot{Time: s.timeLocked(now), Paused: s.paused}
	for _, d := range s.dials {
		snap.Names = append(snap.Names, d.Name)
		snap.Values = append(snap.Values, float32(d.at(now)))
	}
	return snap
}

func (s *State) timeLocked(now time.Time) float64 {
	if s.paused {
		return s.frozen
	}
	return now.Sub(s.epoch).Seconds()
}

// Dials is every dial, in order.
func (s *State) Dials() []Dial {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Dial, len(s.dials))
	for i, d := range s.dials {
		out[i] = d.Dial
	}
	return out
}

// Names is every dial's name, in order: the order of the generated ShaderUniforms fields.
func (s *State) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.dials))
	for i, d := range s.dials {
		out[i] = d.Name
	}
	return out
}

func (s *State) find(name string) *dial {
	for _, d := range s.dials {
		if d.Name == name {
			return d
		}
	}
	return nil
}

// Set moves the named dials to new values, clamped to their ranges. With glide > 0 each eases there from where it
// is now; a person dragging a slider wants 0. It changes nothing if any name is unknown or any value isn't finite.
func (s *State) Set(values map[string]float64, glide time.Duration) error {
	s.mu.Lock()
	for name, v := range values {
		if s.find(name) == nil {
			s.mu.Unlock()
			return fmt.Errorf("no dial %q (dials: %v)", name, s.namesLocked())
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			s.mu.Unlock()
			return fmt.Errorf("dial %q: %v isn't a number", name, v)
		}
	}
	now := s.now()
	for name, v := range values {
		d := s.find(name)
		d.from = d.at(now)
		d.start = now
		d.glide = glide
		d.Value = math.Min(math.Max(v, d.Min), d.Max)
	}
	s.mu.Unlock()
	s.changed()
	return nil
}

func (s *State) namesLocked() []string {
	out := make([]string, len(s.dials))
	for i, d := range s.dials {
		out[i] = d.Name
	}
	return out
}

// Define adds a dial, or changes an existing one's label and range (keeping its value, clamped). New dials go at
// the end so programs compiled before keep reading the right bytes; a shader needs recompiling to read a new one.
// It reports whether the dial is new.
func (s *State) Define(d Dial) (bool, error) {
	if err := msl.ValidDialName(d.Name); err != nil {
		return false, err
	}
	for _, v := range []float64{d.Min, d.Max, d.Default} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false, fmt.Errorf("dial %q: min, max and default must be numbers", d.Name)
		}
	}
	if d.Min >= d.Max {
		return false, fmt.Errorf("dial %q: min %v must be below max %v", d.Name, d.Min, d.Max)
	}
	d.Default = math.Min(math.Max(d.Default, d.Min), d.Max)
	if d.Label == "" {
		d.Label = d.Name
	}
	s.mu.Lock()
	added := false
	if old := s.find(d.Name); old != nil {
		now := s.now()
		v := math.Min(math.Max(old.at(now), d.Min), d.Max)
		old.Label, old.Min, old.Max, old.Default = d.Label, d.Min, d.Max, d.Default
		old.Value, old.glide = v, 0
	} else {
		if len(s.dials) >= msl.MaxDials {
			s.mu.Unlock()
			return false, fmt.Errorf("already %d dials, the most there can be", msl.MaxDials)
		}
		d.Value = d.Default
		s.dials = append(s.dials, &dial{Dial: d})
		added = true
	}
	s.mu.Unlock()
	s.changed()
	return added, nil
}

// Reset moves every dial back to its default, gliding.
func (s *State) Reset() {
	s.mu.Lock()
	vals := map[string]float64{}
	for _, d := range s.dials {
		vals[d.Name] = d.Default
	}
	s.mu.Unlock()
	_ = s.Set(vals, Glide)
}

// Pause stops or restarts the clock; iTime carries on from where it stopped.
func (s *State) Pause(paused bool) {
	s.mu.Lock()
	now := s.now()
	if paused && !s.paused {
		s.frozen = s.timeLocked(now)
	} else if !paused && s.paused {
		s.epoch = now.Add(-time.Duration(s.frozen * float64(time.Second)))
	}
	s.paused = paused
	s.mu.Unlock()
	s.changed()
}

// Rewind sets iTime back to zero.
func (s *State) Rewind() {
	s.mu.Lock()
	s.epoch = s.now()
	s.frozen = 0
	s.mu.Unlock()
	s.changed()
}
