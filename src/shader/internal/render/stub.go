package render

// NewStub is a Presenter that draws nothing: Compile and Present report ErrUnsupported, and Clear still clears the
// surface in Hive. It is the Presenter off macOS, and the fallback on a Mac with no Metal device.
func NewStub(s Surfaces) Presenter { return stub{s} }

type stub struct{ s Surfaces }

func (stub) Compile(string, string) error { return ErrUnsupported }

func (stub) Present(draws []Draw) []error {
	errs := make([]error, len(draws))
	for i := range errs {
		errs[i] = ErrUnsupported
	}
	return errs
}

func (p stub) Clear(key string) {
	if p.s != nil {
		p.s.ClearSurface(key)
	}
}

func (stub) Close() {}
