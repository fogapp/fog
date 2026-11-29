// Package neterr answers one question about an error: did the network fail
// to carry the request, or did the far end answer? The difference decides
// what fog may conclude. A copy that could not be reached is not a damaged
// copy, a push endpoint that could not be dialled is not a dead
// subscription, and an alarm raised on the first kind is false every time
// the Internet is down.
package neterr

import (
	"context"
	"errors"
	"io"
	"net"
	"syscall"
)

// Transport reports whether err is the network's failure: a name that did
// not resolve, a connection that was refused, reset, timed out or cut off
// mid-body, or an unreachable route. An HTTP status, a checksum mismatch
// and a cancelled context are not. A deadline that ran out is: a link that
// is down often shows as nothing but silence.
func Transport(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var dns *net.DNSError
	var op *net.OpError
	if errors.As(err, &dns) || errors.As(err, &op) {
		return true
	}
	for _, errno := range []syscall.Errno{
		syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE,
		syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.ENETDOWN, syscall.ETIMEDOUT,
	} {
		if errors.Is(err, errno) {
			return true
		}
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
