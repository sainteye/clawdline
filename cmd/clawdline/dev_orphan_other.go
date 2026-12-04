//go:build !unix

package main

func devProcessGone(_ int) bool {
	return false
}
