package pool

import "sync"

// Lease is one holder's use of one slot.
type Lease struct {
	mu    sync.Mutex
	pool  *Pool
	slot  int
	fence uint64
}

// Valid reports whether the slot is still this lease's.
func (l *Lease) Valid() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pool.holds(l.slot, l.fence)
}

// Close gives the slot back.
func (l *Lease) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pool.release(l.slot, l.fence)
}
