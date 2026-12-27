//go:build unix

package platform

import (
	"context"
	"testing"
	"time"
)

// TestResolve_ANamedPipeNeverHoldsTheRead: a named pipe where the symbols,
// the digests or the links file was is refused at once, never waited on for a
// writer: Resolve is an error, and so is ReadLinks. Break: open one of them
// with os.Open, and a read hangs on it.
func TestResolve_ANamedPipeNeverHoldsTheRead(t *testing.T) {
	for name, at := range map[string]func(string) string{"symbols": symbolsPath, "digests": digestsPath} {
		root := snapSynced(t)
		fifoAt(t, at(root))
		done := make(chan error, 1)
		go func() {
			_, err := Resolve(context.Background(), root, "F")
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("a named pipe for the %s: resolved, want an error", name)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("a named pipe for the %s holds Resolve", name)
		}
	}
	root := snapSynced(t)
	fifoAt(t, LinksPath(root))
	done := make(chan error, 1)
	go func() {
		links, err := ReadLinks(root)
		if links != nil {
			err = nil
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a named pipe for the links: read, want an error and no link")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a named pipe for the links holds ReadLinks")
	}
}
