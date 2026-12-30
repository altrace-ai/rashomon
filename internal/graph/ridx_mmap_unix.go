//go:build unix

package graph

import (
	"math"
	"os"
	"syscall"
)

func mmapRidxFile(f *os.File, size int64) ([]byte, func() error, error) {
	if size < ridxHeaderSize || size > int64(math.MaxInt) {
		return nil, nil, errRidxCorrupt
	}
	b, err := syscall.Mmap(int(f.Fd()), 0, int(size), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return nil, nil, err
	}
	return b, func() error { return syscall.Munmap(b) }, nil
}
