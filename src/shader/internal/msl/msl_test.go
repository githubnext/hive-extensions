package msl

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"
)

func TestPackMatchesStruct(t *testing.T) {
	f := Frame{Time: 1.5, TimeDelta: 0.016, Frame: 7, Resolution: [2]float32{800, 600}, PixelRatio: 2, Mouse: [4]float32{1, 2, -3, -4}}
	b := Pack(f, []float32{0.25, 9})
	if len(b) != 64 || Size(2) != 64 || Size(4) != 64 || Size(5) != 80 {
		t.Fatalf("sizes: len %d, Size(2) %d, Size(4) %d, Size(5) %d", len(b), Size(2), Size(4), Size(5))
	}
	f32 := func(off int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b[off:])) }
	for off, want := range map[int]float32{0: 1, 4: 2, 8: -3, 12: -4, 16: 800, 20: 600, 24: 1.5, 28: 0.016, 36: 2, 48: 0.25, 52: 9} {
		if got := f32(off); got != want {
			t.Errorf("offset %d = %v, want %v", off, got, want)
		}
	}
	if got := binary.LittleEndian.Uint32(b[32:]); got != 7 {
		t.Errorf("iFrame = %d", got)
	}
	// The struct declares the same order: four floats of iMouse, then the fixed scalars, then the dials.
	s := Struct([]string{"speed", "warp"})
	order := []string{"float4 iMouse", "float2 iResolution", "float iTime", "float iTimeDelta", "int iFrame",
		"float iPixelRatio", "float _hivePad0", "float _hivePad1", "float speed", "float warp"}
	at := 0
	for _, field := range order {
		i := strings.Index(s[at:], field)
		if i < 0 {
			t.Fatalf("struct lacks %q after offset %d:\n%s", field, at, s)
		}
		at += i
	}
}

func TestAssemble(t *testing.T) {
	src := "float4 mainImage(float2 fragCoord, constant ShaderUniforms& u) { return float4(u.speed); }"
	full, err := Assemble("glow", src, []string{"speed"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"#include <metal_stdlib>", "float speed;", "#line 1 \"glow.metal\"\n" + src + "\n",
		"vertex HiveVertexOut " + VertexFunction, "fragment float4 " + FragmentFunction} {
		if !strings.Contains(full, want) {
			t.Errorf("assembled source lacks %q", want)
		}
	}
	if _, err := Assemble("glow", "float4 main() {}", nil); err == nil || !strings.Contains(err.Error(), "mainImage") {
		t.Errorf("no mainImage: %v", err)
	}
	if _, err := Assemble("../x", src, nil); err == nil {
		t.Error("a path as a shader name was accepted")
	}
}

func TestDialNames(t *testing.T) {
	for _, ok := range []string{"speed", "warp2", "glow_amount"} {
		if err := ValidDialName(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "2x", "iTime", "float", "hive_x", "has space", "a-b", strings.Repeat("x", 33)} {
		if ValidDialName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
