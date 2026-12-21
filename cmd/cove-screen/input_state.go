package main

type mouseButtonState uint32

func (s *mouseButtonState) applied(flags uint32) {
	*s |= mouseButtonState(flags & (2 | 8 | 32))
	*s &^= mouseButtonState((flags & (4 | 16 | 64)) >> 1)
}

func (s mouseButtonState) releases() uint32 {
	return uint32(s) << 1
}
