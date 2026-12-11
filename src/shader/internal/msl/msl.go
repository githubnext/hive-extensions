// Package msl turns a ShaderToy-style `.metal` file into a complete Metal Shading Language program, and packs the
// uniforms that program reads. The struct it generates and the bytes Pack writes are defined in one place, here,
// so they can't drift apart.
//
// A shader file defines one function:
//
//	float4 mainImage(float2 fragCoord, constant ShaderUniforms& u)
//
// fragCoord is in pixels with the origin at the bottom left, as in ShaderToy. u carries iTime, iTimeDelta,
// iFrame, iResolution (pixels), iPixelRatio, iMouse and one float per dial (u.speed, u.scale, …).
package msl

import (
	"encoding/binary"
	"fmt"
	"math"
	"regexp"
	"strings"
)

// Entry points the renderer looks up in every compiled program.
const (
	VertexFunction   = "hive_vs"
	FragmentFunction = "hive_fs"
)

// HeaderSize is the byte size of the fixed uniforms before the first dial.
const HeaderSize = 48

// MaxDials bounds the dials: setFragmentBytes takes at most 4 KB, and a pane of more than this many sliders isn't
// a control panel any more.
const MaxDials = 32

// Frame is the per-pane, per-frame part of the uniforms.
type Frame struct {
	Time       float32
	TimeDelta  float32
	Frame      int32
	Resolution [2]float32 // pixels
	PixelRatio float32
	Mouse      [4]float32 // ShaderToy iMouse, pixels, bottom-left origin
}

var identRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,31}$`)

// reserved can't be dial names: the fixed fields, and words that would break the generated struct.
var reserved = map[string]bool{
	"iTime": true, "iTimeDelta": true, "iFrame": true, "iResolution": true, "iPixelRatio": true, "iMouse": true,
	"float": true, "int": true, "uint": true, "bool": true, "half": true, "struct": true, "constant": true,
	"device": true, "thread": true, "return": true, "if": true, "else": true, "for": true, "while": true,
	"do": true, "switch": true, "case": true, "default": true, "break": true, "continue": true, "true": true,
	"false": true, "static": true, "const": true, "inline": true, "using": true, "namespace": true,
	"metal": true, "kernel": true, "vertex": true, "fragment": true, "void": true, "sizeof": true,
}

// ValidDialName reports whether name can be a dial: a short Metal identifier, not a fixed uniform, not reserved.
func ValidDialName(name string) error {
	if !identRe.MatchString(name) || strings.HasPrefix(name, "hive") {
		return fmt.Errorf("dial name %q: use a letter then letters, digits or _ (at most 32), not starting with hive", name)
	}
	if reserved[name] {
		return fmt.Errorf("dial name %q is reserved", name)
	}
	return nil
}

var shaderNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidShaderName reports whether name can name a shader file (name.metal).
func ValidShaderName(name string) error {
	if !shaderNameRe.MatchString(name) {
		return fmt.Errorf("shader name %q: use lowercase letters, digits, - and _ (at most 64), e.g. \"plasma\"", name)
	}
	return nil
}

// Struct is the MSL declaration of ShaderUniforms for these dials, in order. Pack writes exactly this layout.
func Struct(dials []string) string {
	var b strings.Builder
	b.WriteString("struct ShaderUniforms {\n")
	b.WriteString("    float4 iMouse;       // xy: pointer, zw: last press (negative once released)\n")
	b.WriteString("    float2 iResolution;  // pixels\n")
	b.WriteString("    float iTime;         // seconds, shared by every pane\n")
	b.WriteString("    float iTimeDelta;\n")
	b.WriteString("    int iFrame;\n")
	b.WriteString("    float iPixelRatio;   // pixels per point\n")
	b.WriteString("    float _hivePad0;\n")
	b.WriteString("    float _hivePad1;\n")
	for _, d := range dials {
		fmt.Fprintf(&b, "    float %s;\n", d)
	}
	b.WriteString("};\n")
	return b.String()
}

// Size is the byte length Pack produces for n dials: rounded up to the struct's 16-byte alignment.
func Size(n int) int {
	s := HeaderSize + 4*n
	return (s + 15) &^ 15
}

// Pack writes the uniforms for f and these dial values, in the layout Struct declares.
func Pack(f Frame, dials []float32) []byte {
	buf := make([]byte, Size(len(dials)))
	le := binary.LittleEndian
	put := func(off int, v float32) { le.PutUint32(buf[off:], math.Float32bits(v)) }
	for i, v := range f.Mouse {
		put(4*i, v)
	}
	put(16, f.Resolution[0])
	put(20, f.Resolution[1])
	put(24, f.Time)
	put(28, f.TimeDelta)
	le.PutUint32(buf[32:], uint32(f.Frame))
	put(36, f.PixelRatio)
	for i, v := range dials {
		put(HeaderSize+4*i, v)
	}
	return buf
}

var mainImageRe = regexp.MustCompile(`float4\s+mainImage\s*\(`)

// Assemble is the whole program for one shader file: prelude, uniforms, helpers, the file (with #line so Metal's
// errors point into it), and the vertex and fragment entry points.
func Assemble(name, source string, dials []string) (string, error) {
	if err := ValidShaderName(name); err != nil {
		return "", err
	}
	if !mainImageRe.MatchString(source) {
		return "", fmt.Errorf("%s.metal: no mainImage; define float4 mainImage(float2 fragCoord, constant ShaderUniforms& u)", name)
	}
	var b strings.Builder
	b.WriteString("#include <metal_stdlib>\nusing namespace metal;\n\n")
	b.WriteString(Struct(dials))
	b.WriteString(helpers)
	fmt.Fprintf(&b, "#line 1 \"%s.metal\"\n", name)
	b.WriteString(source)
	if !strings.HasSuffix(source, "\n") {
		b.WriteString("\n")
	}
	b.WriteString("#line 1 \"hive-shader-entry\"\n")
	b.WriteString(entry)
	return b.String(), nil
}

// Helpers lists the functions every shader may call, for agents reading the tool descriptions.
const Helpers = "hash21(float2)->float, hash22(float2)->float2, noise2(float2)->float, fbm(float2)->float, " +
	"rot2(float)->float2x2, hue2rgb(float)->float3, palette(t, a, b, c, d)->float3"

const helpers = `
// Helpers every shader can use.
inline float hash21(float2 p) {
    p = fract(p * float2(123.34, 456.21));
    p += dot(p, p + 45.32);
    return fract(p.x * p.y);
}
inline float2 hash22(float2 p) {
    float3 a = fract(float3(p.x, p.y, p.x) * float3(123.34, 234.34, 345.65));
    a += dot(a, a + 34.45);
    return fract(float2(a.x * a.y, a.y * a.z));
}
inline float noise2(float2 p) {
    float2 i = floor(p);
    float2 f = fract(p);
    float2 w = f * f * (3.0 - 2.0 * f);
    float a = hash21(i);
    float b = hash21(i + float2(1.0, 0.0));
    float c = hash21(i + float2(0.0, 1.0));
    float d = hash21(i + float2(1.0, 1.0));
    return mix(mix(a, b, w.x), mix(c, d, w.x), w.y);
}
inline float fbm(float2 p) {
    float v = 0.0;
    float a = 0.5;
    for (int i = 0; i < 5; i++) {
        v += a * noise2(p);
        p = float2(1.6 * p.x + 1.2 * p.y, -1.2 * p.x + 1.6 * p.y);
        a *= 0.5;
    }
    return v;
}
inline float2x2 rot2(float a) {
    float c = cos(a);
    float s = sin(a);
    return float2x2(float2(c, s), float2(-s, c));
}
inline float3 hue2rgb(float h) {
    return saturate(abs(fract(h + float3(0.0, 2.0 / 3.0, 1.0 / 3.0)) * 6.0 - 3.0) - 1.0);
}
inline float3 palette(float t, float3 a, float3 b, float3 c, float3 d) {
    return a + b * cos(6.28318 * (c * t + d));
}

`

// entry is a fullscreen triangle and a fragment function that flips Metal's top-left pixel origin to ShaderToy's
// bottom-left before calling mainImage.
const entry = `
struct HiveVertexOut {
    float4 position [[position]];
};

vertex HiveVertexOut hive_vs(uint vid [[vertex_id]]) {
    float2 p = float2(float((vid << 1) & 2), float(vid & 2));
    HiveVertexOut out;
    out.position = float4(p * 2.0 - 1.0, 0.0, 1.0);
    return out;
}

fragment float4 hive_fs(HiveVertexOut in [[stage_in]], constant ShaderUniforms& u [[buffer(0)]]) {
    float2 fragCoord = float2(in.position.x, u.iResolution.y - in.position.y);
    float4 c = mainImage(fragCoord, u);
    return float4(saturate(c.rgb), 1.0);
}
`
