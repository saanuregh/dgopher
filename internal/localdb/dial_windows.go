//go:build windows

package localdb

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
	"time"
)

// errorPipeBusy is ERROR_PIPE_BUSY: every instance of the pipe is in use.
const errorPipeBusy = syscall.Errno(231)

// errConnRefused is WSAECONNREFUSED, which a TCP port nothing listens on
// gives on Windows; syscall.ECONNREFUSED does not match it there.
const errConnRefused = syscall.Errno(10061)

func dial(ctx context.Context, e Endpoint) (stream, error) {
	switch e.Network {
	case "unix", "tcp":
		return (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, e.Network, e.Address)
	case "npipe":
		return dialPipe(ctx, e.Address)
	}
	return nil, errUnsupported
}

// dialPipe opens a named pipe for overlapped I/O, which os registers with
// the runtime poller, so the file honors SetDeadline.
func dialPipe(ctx context.Context, name string) (stream, error) {
	f, err := os.OpenFile(name, os.O_RDWR|syscall.FILE_FLAG_OVERLAPPED, 0)
	if errors.Is(err, errorPipeBusy) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(dialTimeout / 5):
		}
		f, err = os.OpenFile(name, os.O_RDWR|syscall.FILE_FLAG_OVERLAPPED, 0)
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}
