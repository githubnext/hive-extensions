//go:build darwin

package render

// The Metal presenter, in pure Go: purego calls the Objective-C runtime, Metal, IOSurface and CoreFoundation
// directly, so the extension builds with CGO_ENABLED=0, as the registry builds every Go extension.
//
// Per pane it keeps two global BGRA IOSurfaces, each wrapped by an MTLTexture, and alternates between them: Hive
// composites the one presented last while the next frame renders into the other. A frame is a fullscreen triangle
// running the shader's fragment function; once the GPU has finished, the surface's id goes to Hive through
// PresentIOSurface. Every call here runs on Engine's locked thread, inside an autorelease pool.

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/githubnext/hive-extensions/src/shader/internal/msl"
)

const (
	pixelFormatBGRA8Unorm   = 80         // MTLPixelFormatBGRA8Unorm
	ioSurfacePixelFormatBGR = 0x42475241 // 'BGRA', kCVPixelFormatType_32BGRA
	textureUsageShaderRead  = 1          // MTLTextureUsageShaderRead
	textureUsageRenderTgt   = 4          // MTLTextureUsageRenderTarget
	loadActionDontCare      = 0          // MTLLoadActionDontCare: the triangle covers every pixel
	storeActionStore        = 1          // MTLStoreActionStore
	primitiveTriangle       = 3          // MTLPrimitiveTypeTriangle
	cmdBufferStatusError    = 5          // MTLCommandBufferStatusError
	utf8Encoding            = 4          // NSUTF8StringEncoding
)

var (
	loadOnce sync.Once
	loadErr  error

	mtlCreateSystemDefaultDevice func() objc.ID
	ioSurfaceCreate              func(props objc.ID) uintptr
	ioSurfaceGetID               func(s uintptr) uint32
	ioSurfaceAlignProperty       func(key objc.ID, value uint) uint
	cfRelease                    func(p uintptr)

	clsNSString, clsNSNumber, clsNSMutableDictionary, clsNSAutoreleasePool objc.ID
	clsMTLRenderPipelineDescriptor, clsMTLTextureDescriptor                objc.ID
	clsMTLRenderPassDescriptor                                             objc.ID

	selNew, selAlloc, selInit, selRelease, selDrain                                        objc.SEL
	selStringWithUTF8String, selUTF8String, selLocalizedDescription                        objc.SEL
	selNumberWithInt, selNumberWithUnsignedInt, selNumberWithBool, selSetObjectForKey      objc.SEL
	selNewCommandQueue, selNewLibraryWithSource, selNewFunctionWithName                    objc.SEL
	selSetVertexFunction, selSetFragmentFunction, selColorAttachments, selObjectAtIndexed  objc.SEL
	selSetPixelFormat, selNewRenderPipelineState, selTexture2DDescriptor, selSetUsage      objc.SEL
	selNewTextureWithDescriptorIOSurface, selRenderPassDescriptor, selSetTexture           objc.SEL
	selSetLoadAction, selSetStoreAction, selCommandBuffer, selRenderCommandEncoderWithDesc objc.SEL
	selSetRenderPipelineState, selSetFragmentBytes, selDrawPrimitives, selEndEncoding      objc.SEL
	selCommit, selWaitUntilCompleted, selStatus, selError                                  objc.SEL
)

func dlopen(path string) (uintptr, error) {
	h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return 0, fmt.Errorf("load %s: %w", path, err)
	}
	return h, nil
}

func load() error {
	loadOnce.Do(func() {
		libs := map[string]uintptr{}
		for _, fw := range []string{"Foundation", "CoreFoundation", "Metal", "IOSurface"} {
			h, err := dlopen("/System/Library/Frameworks/" + fw + ".framework/" + fw)
			if err != nil {
				loadErr = err
				return
			}
			libs[fw] = h
		}
		purego.RegisterLibFunc(&mtlCreateSystemDefaultDevice, libs["Metal"], "MTLCreateSystemDefaultDevice")
		purego.RegisterLibFunc(&ioSurfaceCreate, libs["IOSurface"], "IOSurfaceCreate")
		purego.RegisterLibFunc(&ioSurfaceGetID, libs["IOSurface"], "IOSurfaceGetID")
		purego.RegisterLibFunc(&ioSurfaceAlignProperty, libs["IOSurface"], "IOSurfaceAlignProperty")
		purego.RegisterLibFunc(&cfRelease, libs["CoreFoundation"], "CFRelease")

		cls := func(n string) objc.ID { return objc.ID(objc.GetClass(n)) }
		clsNSString, clsNSNumber = cls("NSString"), cls("NSNumber")
		clsNSMutableDictionary, clsNSAutoreleasePool = cls("NSMutableDictionary"), cls("NSAutoreleasePool")
		clsMTLRenderPipelineDescriptor = cls("MTLRenderPipelineDescriptor")
		clsMTLTextureDescriptor = cls("MTLTextureDescriptor")
		clsMTLRenderPassDescriptor = cls("MTLRenderPassDescriptor")

		sel := objc.RegisterName
		selNew, selAlloc, selInit, selRelease, selDrain = sel("new"), sel("alloc"), sel("init"), sel("release"), sel("drain")
		selStringWithUTF8String, selUTF8String = sel("stringWithUTF8String:"), sel("UTF8String")
		selLocalizedDescription = sel("localizedDescription")
		selNumberWithInt, selNumberWithUnsignedInt = sel("numberWithInt:"), sel("numberWithUnsignedInt:")
		selNumberWithBool, selSetObjectForKey = sel("numberWithBool:"), sel("setObject:forKey:")
		selNewCommandQueue = sel("newCommandQueue")
		selNewLibraryWithSource = sel("newLibraryWithSource:options:error:")
		selNewFunctionWithName = sel("newFunctionWithName:")
		selSetVertexFunction, selSetFragmentFunction = sel("setVertexFunction:"), sel("setFragmentFunction:")
		selColorAttachments, selObjectAtIndexed = sel("colorAttachments"), sel("objectAtIndexedSubscript:")
		selSetPixelFormat = sel("setPixelFormat:")
		selNewRenderPipelineState = sel("newRenderPipelineStateWithDescriptor:error:")
		selTexture2DDescriptor = sel("texture2DDescriptorWithPixelFormat:width:height:mipmapped:")
		selSetUsage = sel("setUsage:")
		selNewTextureWithDescriptorIOSurface = sel("newTextureWithDescriptor:iosurface:plane:")
		selRenderPassDescriptor, selSetTexture = sel("renderPassDescriptor"), sel("setTexture:")
		selSetLoadAction, selSetStoreAction = sel("setLoadAction:"), sel("setStoreAction:")
		selCommandBuffer = sel("commandBuffer")
		selRenderCommandEncoderWithDesc = sel("renderCommandEncoderWithDescriptor:")
		selSetRenderPipelineState = sel("setRenderPipelineState:")
		selSetFragmentBytes = sel("setFragmentBytes:length:atIndex:")
		selDrawPrimitives = sel("drawPrimitives:vertexStart:vertexCount:")
		selEndEncoding, selCommit = sel("endEncoding"), sel("commit")
		selWaitUntilCompleted, selStatus, selError = sel("waitUntilCompleted"), sel("status"), sel("error")
	})
	return loadErr
}

// pool runs f inside an autorelease pool.
func pool(f func()) {
	p := clsNSAutoreleasePool.Send(selNew)
	defer p.Send(selDrain)
	f()
}

func nsString(s string) objc.ID { return clsNSString.Send(selStringWithUTF8String, s) }

func goString(ns objc.ID) string {
	if ns == 0 {
		return ""
	}
	return objc.Send[string](ns, selUTF8String)
}

func nsError(err objc.ID) string {
	if err == 0 {
		return "unknown error"
	}
	return goString(err.Send(selLocalizedDescription))
}

type surface struct {
	ref uintptr // IOSurfaceRef
	tex objc.ID // id<MTLTexture> on it
	id  uint32
}

type pane struct {
	size Size
	bufs [2]surface
	next int
}

type metal struct {
	s         Surfaces
	device    objc.ID
	queue     objc.ID
	pipelines map[string]objc.ID
	panes     map[string]*pane
}

// New is the Metal presenter on the system's default GPU.
func New(s Surfaces) (Presenter, error) {
	if err := load(); err != nil {
		return nil, err
	}
	dev := mtlCreateSystemDefaultDevice()
	if dev == 0 {
		return nil, fmt.Errorf("no Metal device")
	}
	return &metal{
		s:         s,
		device:    dev,
		queue:     dev.Send(selNewCommandQueue),
		pipelines: map[string]objc.ID{},
		panes:     map[string]*pane{},
	}, nil
}

func (m *metal) Compile(name, source string) (err error) {
	pool(func() {
		var errObj objc.ID
		lib := m.device.Send(selNewLibraryWithSource, nsString(source), objc.ID(0), unsafe.Pointer(&errObj))
		if lib == 0 {
			err = fmt.Errorf("%s", nsError(errObj))
			return
		}
		defer lib.Send(selRelease)
		vs := lib.Send(selNewFunctionWithName, nsString(msl.VertexFunction))
		fs := lib.Send(selNewFunctionWithName, nsString(msl.FragmentFunction))
		if vs == 0 || fs == 0 {
			err = fmt.Errorf("compiled, but %s or %s is missing", msl.VertexFunction, msl.FragmentFunction)
			return
		}
		defer vs.Send(selRelease)
		defer fs.Send(selRelease)

		desc := clsMTLRenderPipelineDescriptor.Send(selAlloc).Send(selInit)
		defer desc.Send(selRelease)
		desc.Send(selSetVertexFunction, vs)
		desc.Send(selSetFragmentFunction, fs)
		desc.Send(selColorAttachments).Send(selObjectAtIndexed, uint(0)).Send(selSetPixelFormat, uint(pixelFormatBGRA8Unorm))

		errObj = 0
		pso := m.device.Send(selNewRenderPipelineState, desc, unsafe.Pointer(&errObj))
		if pso == 0 {
			err = fmt.Errorf("pipeline: %s", nsError(errObj))
			return
		}
		if old := m.pipelines[name]; old != 0 {
			old.Send(selRelease)
		}
		m.pipelines[name] = pso
	})
	return err
}

// newSurface is a global BGRA IOSurface of size, and a render-target texture on it.
func (m *metal) newSurface(size Size) (surface, error) {
	var s surface
	var err error
	pool(func() {
		num := func(v int) objc.ID { return clsNSNumber.Send(selNumberWithInt, int32(v)) }
		bpr := ioSurfaceAlignProperty(nsString("IOSurfaceBytesPerRow"), uint(size.W*4))
		props := clsNSMutableDictionary.Send(selNew)
		defer props.Send(selRelease)
		set := func(k string, v objc.ID) { props.Send(selSetObjectForKey, v, nsString(k)) }
		set("IOSurfaceWidth", num(size.W))
		set("IOSurfaceHeight", num(size.H))
		set("IOSurfaceBytesPerElement", num(4))
		set("IOSurfaceBytesPerRow", num(int(bpr)))
		set("IOSurfacePixelFormat", clsNSNumber.Send(selNumberWithUnsignedInt, uint32(ioSurfacePixelFormatBGR)))
		set("IOSurfaceIsGlobal", clsNSNumber.Send(selNumberWithBool, true))

		s.ref = ioSurfaceCreate(props)
		if s.ref == 0 {
			err = fmt.Errorf("IOSurfaceCreate %dx%d failed", size.W, size.H)
			return
		}
		s.id = ioSurfaceGetID(s.ref)

		td := clsMTLTextureDescriptor.Send(selTexture2DDescriptor, uint(pixelFormatBGRA8Unorm), uint(size.W), uint(size.H), false)
		td.Send(selSetUsage, uint(textureUsageShaderRead|textureUsageRenderTgt))
		s.tex = m.device.Send(selNewTextureWithDescriptorIOSurface, td, s.ref, uint(0))
		if s.tex == 0 {
			cfRelease(s.ref)
			s = surface{}
			err = fmt.Errorf("no Metal texture on the IOSurface (%dx%d)", size.W, size.H)
		}
	})
	return s, err
}

func (s *surface) free() {
	if s.tex != 0 {
		s.tex.Send(selRelease)
	}
	if s.ref != 0 {
		cfRelease(s.ref)
	}
	*s = surface{}
}

func (m *metal) pane(key string, size Size) (*pane, error) {
	p := m.panes[key]
	if p != nil && p.size == size {
		return p, nil
	}
	if p != nil {
		for i := range p.bufs {
			p.bufs[i].free()
		}
	}
	np := &pane{size: size}
	for i := range np.bufs {
		s, err := m.newSurface(size)
		if err != nil {
			for j := range i {
				np.bufs[j].free()
			}
			delete(m.panes, key)
			return nil, err
		}
		np.bufs[i] = s
	}
	m.panes[key] = np
	return np, nil
}

func (m *metal) Present(draws []Draw) []error {
	errs := make([]error, len(draws))
	type sent struct {
		i   int
		cb  objc.ID
		key string
		id  uint32
		p   *pane
	}
	var out []sent
	pool(func() {
		for i, d := range draws {
			pso := m.pipelines[d.Shader]
			if pso == 0 {
				errs[i] = fmt.Errorf("shader %q isn't compiled", d.Shader)
				continue
			}
			if len(d.Uniforms) == 0 || len(d.Uniforms) > 4096 {
				errs[i] = fmt.Errorf("uniforms are %d bytes; Metal takes 1 to 4096", len(d.Uniforms))
				continue
			}
			p, err := m.pane(d.Key, d.Size.Clamp())
			if err != nil {
				errs[i] = err
				continue
			}
			buf := p.bufs[p.next]

			rpd := clsMTLRenderPassDescriptor.Send(selRenderPassDescriptor)
			ca := rpd.Send(selColorAttachments).Send(selObjectAtIndexed, uint(0))
			ca.Send(selSetTexture, buf.tex)
			ca.Send(selSetLoadAction, uint(loadActionDontCare))
			ca.Send(selSetStoreAction, uint(storeActionStore))

			cb := m.queue.Send(selCommandBuffer)
			enc := cb.Send(selRenderCommandEncoderWithDesc, rpd)
			enc.Send(selSetRenderPipelineState, pso)
			enc.Send(selSetFragmentBytes, d.Uniforms, uint(len(d.Uniforms)), uint(0))
			enc.Send(selDrawPrimitives, uint(primitiveTriangle), uint(0), uint(3))
			enc.Send(selEndEncoding)
			cb.Send(selCommit)
			out = append(out, sent{i, cb, d.Key, buf.id, p})
		}
		for _, s := range out {
			s.cb.Send(selWaitUntilCompleted)
			if objc.Send[uint](s.cb, selStatus) == cmdBufferStatusError {
				errs[s.i] = fmt.Errorf("GPU: %s", nsError(s.cb.Send(selError)))
				continue
			}
			s.p.next ^= 1
			m.s.PresentIOSurface(s.key, s.id)
		}
	})
	return errs
}

func (m *metal) Clear(key string) {
	if p := m.panes[key]; p != nil {
		for i := range p.bufs {
			p.bufs[i].free()
		}
		delete(m.panes, key)
	}
	m.s.ClearSurface(key)
}

func (m *metal) Close() {
	for key := range m.panes {
		m.Clear(key)
	}
	for _, pso := range m.pipelines {
		pso.Send(selRelease)
	}
	m.pipelines = map[string]objc.ID{}
	if m.queue != 0 {
		m.queue.Send(selRelease)
		m.queue = 0
	}
}
