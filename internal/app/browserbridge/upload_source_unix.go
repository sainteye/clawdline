//go:build !windows

package browserbridge

import (
	"os"

	"golang.org/x/sys/unix"
)

func openUploadRegular(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
}
