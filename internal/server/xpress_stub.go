//go:build !windows

package server

import "fmt"

func compressXpress(payload []byte) ([]byte, error) {
	return nil, fmt.Errorf("xpress compression is only available on Windows")
}

func decompressXpress(payload []byte) ([]byte, error) {
	return nil, fmt.Errorf("xpress decompression is only available on Windows")
}
