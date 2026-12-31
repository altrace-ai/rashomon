package pool

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func acquire(t *testing.T, p *Pool) *Lease {
	t.Helper()
	l, err := p.Acquire(1)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestAcquireBacksOffBetweenAttempts(t *testing.T) {
	p := New(1)
	var slept []time.Duration
	p.sleep = func(d time.Duration) { slept = append(slept, d) }
	acquire(t, p)
	if _, err := p.Acquire(4); !errors.Is(err, ErrExhausted) {
		t.Fatalf("Acquire = %v, want ErrExhausted", err)
	}
	if want := []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond}; !slices.Equal(slept, want) {
		t.Errorf("slept %v, want %v", slept, want)
	}
}

func TestCloseFreesTheSlot(t *testing.T) {
	p := New(1)
	if err := acquire(t, p).Close(); err != nil {
		t.Fatal(err)
	}
	acquire(t, p)
}

func TestCloseAfterExpiryIsNotAnError(t *testing.T) {
	p := New(1)
	l := acquire(t, p)
	p.Expire(l)
	if err := l.Close(); err != nil {
		t.Errorf("Close after Expire = %v, want nil", err)
	}
}

func TestClosingTwiceIsNotAnError(t *testing.T) {
	l := acquire(t, New(1))
	for range 2 {
		if err := l.Close(); err != nil {
			t.Errorf("Close = %v, want nil", err)
		}
	}
}
