package config

import (
	"errors"
	"math"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
)

const DefaultDispatchTimeout = nanoflare.DefaultDispatchTimeout

// The dispatcher timer and wall_ms both use integer milliseconds.
func ParseDispatchTimeout(value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d < time.Millisecond || d%time.Millisecond != 0 || d.Milliseconds() > math.MaxInt32 {
		return 0, errors.New("dispatch-timeout (NANOFLARE_DISPATCH_TIMEOUT) must be a Go duration in whole milliseconds from 1ms to 2147483647ms")
	}
	return d, nil
}
