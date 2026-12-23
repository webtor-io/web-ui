package guestlib

// Helper gives templates the guest library's gate.
type Helper struct{ s *Store }

func NewHelper(s *Store) *Helper {
	return &Helper{s: s}
}

// GuestLibraryOn is the write gate, not the read one: whether a guest's
// "add to library" saves.
func (h *Helper) GuestLibraryOn() bool {
	return h.s.Writes()
}
