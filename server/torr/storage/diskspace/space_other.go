//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !dragonfly

package diskspace

import "errors"

func Available(path string) (uint64, error) {
	return 0, errors.New("free disk space check is unsupported on this platform")
}
