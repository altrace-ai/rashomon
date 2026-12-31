// Package pool leases a fixed number of slots.
//
// Lock order: Lease.mu before Pool.mu, never the other way round.
package pool

import (
	"errors"
	"sync"
	"time"
)

var (
	// ErrExhausted is an Acquire that found no free slot in any attempt.
	ErrExhausted = errors.New("pool: every slot is leased")
	// ErrStale is a lease whose slot is no longer its own.
	ErrStale = errors.New("pool: the lease is stale")
)

type slot struct {
	held bool
	// fence counts the slot's leases. A lease acts on its slot only while the
	// slot's fence is the one it was given: an incident in which a holder that
	// had been expired came back and freed its successor's slot is why.
	fence uint64
}

// Pool is safe for concurrent use.
type Pool struct {
	mu    sync.Mutex
	slots []slot
	sleep func(time.Duration)
}

// New is a pool of n slots.
func New(n int) *Pool { return &Pool{slots: make([]slot, n), sleep: time.Sleep} }

// Acquire leases a free slot, and backs off between attempts.
func (p *Pool) Acquire(attempts int) (*Lease, error) {
	for try := range attempts {
		if try > 0 {
			p.sleep(time.Millisecond << (try - 1))
		}
		if l := p.tryAcquire(); l != nil {
			return l, nil
		}
	}
	return nil, ErrExhausted
}

func (p *Pool) tryAcquire() *Lease {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.slots {
		if s := &p.slots[i]; !s.held {
			s.held = true
			s.fence++
			return &Lease{pool: p, slot: i, fence: s.fence}
		}
	}
	return nil
}

// Expire takes the slot of a holder that stopped answering.
func (p *Pool) Expire(l *Lease) {
	_ = p.release(l.slot, l.fence)
}

func (p *Pool) release(i int, fence uint64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := &p.slots[i]
	if !s.held || s.fence != fence {
		return ErrStale
	}
	s.held = false
	return nil
}

func (p *Pool) holds(i int, fence uint64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.slots[i].held && p.slots[i].fence == fence
}
