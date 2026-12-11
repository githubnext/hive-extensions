//go:build !darwin

package render

// New is the stub Presenter: there is no Metal here.
func New(s Surfaces) (Presenter, error) { return NewStub(s), nil }
