# Shader: live Metal shaders in Hive

A ShaderToy-style extension. Two to four workspace panes each run a `.metal` fragment shader on the GPU. They share
one set of dials (`speed`, `scale`, `hue`, `distortion`, plus any an agent adds), and agents can tune and rewrite
the shaders through MCP tools while they run. Saving a `.metal` file hot-reloads it. Everything is native, with no
web views: each pane renders with Metal into an `MTLTexture` backed by a global BGRA `IOSurface`, which goes to
Hive's `surface` block with `h.PresentIOSurface(key, id)` (extension API 1.8) and comes down with
`h.ClearSurface(key)`.

## Layout

| Path | What |
| --- | --- |
| `hive-extension.json` | Manifest: api 1.8; views `shader` (one per pane) and `dials`; six tools. |
| `shaders/*.metal` | Starters: `plasma` (domain-warp), `sdf` (raymarched), `voronoi` (iridescent), `rings` (reactive). Embedded and seeded into the shader folder once. |
| `cmd/shader` | Wiring. `-dir` sets the shader folder (default `$HIVE_SHADER_DIR`, then `$HIVE_EXTENSION_DATA/shaders`); `-fps` sets the frame rate (default 60). |
| `internal/uniforms` | Shared state: the clock (pause, rewind), ordered dials with clamped, gliding values, and ShaderToy `iMouse`. |
| `internal/msl` | Turns a user shader into a complete Metal library and sets the uniform byte layout. |
| `internal/library` | The shader folder: seeding, validated atomic writes, and deduping so the watcher skips the extension's own writes. |
| `internal/watch` | Polling `.metal` watcher that reports a file only once it stops changing. |
| `internal/render` | `Presenter` interface, frame engine (one locked OS thread), darwin Metal presenter, non-darwin stub. |
| `internal/app` | Panes, blocks views, actions, tools. Doesn't depend on any transport. |
| `internal/rpc` | **Stand-in** stdio JSON-RPC transport (see below). |

## The shader contract

```metal
float4 mainImage(float2 fragCoord, constant ShaderUniforms& u) { ... }
```

`fragCoord` is in pixels with the origin at the bottom left. `u` contains:

- `iMouse` (float4)
- `iResolution` (float2, in pixels)
- `iTime`
- `iTimeDelta`
- `iFrame` (int)
- `iPixelRatio`
- one float per dial, e.g. `u.speed`

These helpers are in scope: `hash21`, `hash22`, `noise2`, `fbm`, `rot2`, `hue2rgb`, `palette`. Compile errors
point at `name.metal:line`. Dials are only appended, never reordered, so adding a dial doesn't move the existing
uniforms.

## Tools

| Tool | Does |
| --- | --- |
| `shader_status` | Lists panes, shaders with compile status and errors, dials, and the clock. |
| `shader_set_uniforms` | Sets `values` (optionally gliding over `glide_ms`), plus `paused`, `rewind`, `reset`. Validates everything first, so a bad name changes nothing. |
| `shader_define_dial` | Adds a dial or changes one's label and range. Shaders that failed on a missing `u.name` are recompiled. |
| `shader_read` / `shader_write` | Read, or write and compile, a shader. A failed compile returns Metal's error, and the pane keeps showing its last good pipeline. |
| `shader_show` | Puts a shader in a pane, or opens a new pane (up to four). |

## Rendering (darwin)

`presenter_darwin.go` uses [purego](https://github.com/ebitengine/purego) to talk to Metal and IOSurface from Go
without cgo. The registry builds Go extensions with `CGO_ENABLED=0`, so cgo and Objective-C files can't be used
here.

For each pane, the presenter keeps two global BGRA IOSurfaces and wraps each one in an `MTLTexture`
(`newTextureWithDescriptor:iosurface:plane:`). It alternates between the two so Hive never reads a surface while
it is being drawn into. Each tick:

1. Encode every pane.
2. Commit once and wait.
3. Present each pane's new surface id.

Uniforms go in with `setFragmentBytes`. Closing a pane frees its surfaces and calls `ClearSurface`. Off darwin,
`render.New` returns a stub that reports shaders as "unchecked" and never presents anything.

## Not yet wired to Hive

`github.com/githubnext/hive/api` and `…/extensions/sdk` couldn't be fetched where this was written: `hive` main had
no 55a442a0 and the Go proxy returned 404. So:

- **`internal/rpc` is a stand-in.** It is newline-delimited JSON-RPC over stdio with its own method names, listed
  in the package comment. App code only sees `app.Host`, which is `PresentIOSurface`, `ClearSurface`,
  `UpdateView`, `OpenPane` and `Log`. Swapping in the SDK means replacing `internal/rpc` and `cmd/shader`'s use of
  it.
- **Guessed shapes:**
  - the manifest's `contributes.views` entries
  - the block fields (`surface`, `slider`, `select`, `button`, `text`)
  - the `view/input` pointer event shape
  - how pane size reaches the extension
- **No registry record yet.** A record would be
  `{"source": {"path": "src/shader"}, "build": {"kind": "go", "main": "./cmd/shader", "output": "bin/shader"}}`.
  It needs `hostapi/capabilities.json` synced to 1.8 first; `internal/registry/source_test.go` checks the manifest
  against the rest already.

## Checks

`scripts/check-sources.sh` (also run in CI) runs gofmt, vet and tests, then vets and builds for darwin arm64 and
amd64 with `CGO_ENABLED=0`.

## Needs a Mac to verify

None of this has run on macOS yet:

- [ ] The frameworks load through purego, and `MTLCreateSystemDefaultDevice` returns a device.
- [ ] The helper prelude and all four starters compile as MSL. So far they've only been reviewed by hand; tests
  check their structure and that every `u.` name they use exists.
- [ ] The IOSurface properties (BGRA, `IsGlobal`, aligned bytes-per-row) work with
  `newTextureWithDescriptor:iosurface:plane:`, using the default storage mode, and Hive's `IOSurfaceLookup` finds
  the surface.
- [ ] The image is the right way up (the fragment entry flips y), the colours are right, and alternating surfaces
  causes no tearing.
- [ ] Autorelease pools don't leak over minutes at 60 fps × 4 panes.
- [ ] Closing a pane clears it in Hive; quitting the extension leaves no surfaces behind.
