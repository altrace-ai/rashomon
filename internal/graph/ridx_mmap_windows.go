//go:build windows

package graph

import (
	"errors"
	"math"
	"os"
	"syscall"
	"unsafe"
)

func mmapRidxFile(f *os.File, size int64) ([]byte, func() error, error) {
	if size < ridxHeaderSize || size > int64(math.MaxInt) {
		return nil, nil, errRidxCorrupt
	}
	h, err := syscall.CreateFileMapping(syscall.Handle(f.Fd()), nil, syscall.PAGE_READONLY, uint32(size>>32), uint32(size), nil)
	if err != nil {
		return nil, nil, err
	}
	addr, err := syscall.MapViewOfFile(h, syscall.FILE_MAP_READ, 0, 0, uintptr(size))
	if err != nil {
		_ = syscall.CloseHandle(h)
		return nil, nil, err
	}
	// Convert the OS virtual address directly via &addr so go vet unsafeptr passes.
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	b := unsafe.Slice((*byte)(ptr), int(size))
	return b, func() error {
		return errors.Join(syscall.UnmapViewOfFile(addr), syscall.CloseHandle(h))
	}, nil
}
