// Package workerhttp handles response header deadlines shared by Worker HTTP transports.
package workerhttp

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

type HeaderTimeout struct {
	Hop   string
	Limit time.Duration
}

func (e *HeaderTimeout) Error() string {
	return fmt.Sprintf("%s timed out waiting for response headers after %s", e.Hop, e.Limit)
}

// net/http has no exported response-header timeout sentinel. Both HTTP/1
// and HTTP/2 use this suffix. Timeout() alone also matches DNS, dial, TLS
// and caller deadlines, none of which should report the header limit.
func Classify(err error, hop string, limit time.Duration) error {
	if err == nil || limit == 0 {
		return err
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() && strings.HasSuffix(err.Error(), ": timeout awaiting response headers") {
		return &HeaderTimeout{Hop: hop, Limit: limit}
	}
	return err
}
