//go:build !unix

package logs

func rotateServiceLogPlatform(_ string, _ int64) (bool, error) {
	return false, nil
}
