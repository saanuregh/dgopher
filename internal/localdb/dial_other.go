//go:build !windows

package localdb

import (
	"context"
	"net"
	"syscall"
)

// errConnRefused is the error of a socket nothing listens on.
const errConnRefused = syscall.ECONNREFUSED

func dial(ctx context.Context, e Endpoint) (stream, error) {
	if e.Network != "unix" && e.Network != "tcp" {
		return nil, errUnsupported
	}
	return (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, e.Network, e.Address)
}
