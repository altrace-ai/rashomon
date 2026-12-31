package pool

import (
	"errors"
	"sync"
	"testing"
)

// expired is a pool of one slot, the lease that lost it and the one that has it.
func expired(t *testing.T) (p *Pool, stale, holder *Lease) {
	t.Helper()
	p = New(1)
	stale, err := p.Acquire(1)
	if err != nil {
		t.Fatal(err)
	}
	p.Expire(stale)
	if holder, err = p.Acquire(1); err != nil {
		t.Fatal(err)
	}
	return p, stale, holder
}

func TestOracleAStaleCloseLeavesTheSuccessorItsSlot(t *testing.T) {
	p, stale, holder := expired(t)
	if err := stale.Close(); err != nil {
		t.Errorf("the stale Close = %v, want nil", err)
	}
	if !holder.Valid() {
		t.Error("the stale Close freed the successor's slot")
	}
	if _, err := p.Acquire(1); !errors.Is(err, ErrExhausted) {
		t.Errorf("Acquire = %v, want ErrExhausted: two holders of one slot", err)
	}
}

func TestOracleConcurrentStaleClosesNeverFreeAHeldSlot(t *testing.T) {
	for range 100 {
		_, stale, holder := expired(t)
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				_ = stale.Close()
				_ = stale.Valid()
			})
		}
		wg.Wait()
		if !holder.Valid() {
			t.Fatal("a concurrent stale Close freed the successor's slot")
		}
		if err := holder.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
