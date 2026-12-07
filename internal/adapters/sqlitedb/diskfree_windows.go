//go:build windows

package sqlitedb

import (
	"syscall"
	"unsafe"
)

var getDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// DiskFree is the space the calling user may still use on the volume that
// holds dir.
func DiskFree(dir string) (int64, error) {
	path, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free, total, all uint64
	ok, _, callErr := syscall.SyscallN(getDiskFreeSpaceEx.Addr(), uintptr(unsafe.Pointer(path)),
		uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&all)))
	if ok == 0 {
		if callErr == 0 {
			return 0, syscall.EINVAL
		}
		return 0, callErr
	}
	return int64(free), nil
}
