package browserbridge

import "os"

func openUploadRegular(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
