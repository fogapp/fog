package neterr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"syscall"
	"testing"
)

func TestTransport(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"nil":               {nil, false},
		"cancelled":         {context.Canceled, false},
		"a plain error":     {errors.New("checksum mismatch"), false},
		"an http status":    {fmt.Errorf("get x: HTTP 403"), false},
		"deadline":          {fmt.Errorf("head: %w", context.DeadlineExceeded), true},
		"no such host":      {&url.Error{Op: "Get", URL: "https://x", Err: &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}}, true},
		"refused":           {fmt.Errorf("put: %w", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}), true},
		"unreachable route": {fmt.Errorf("dial: %w", syscall.ENETUNREACH), true},
		"cut off mid-body":  {fmt.Errorf("reading: %w", io.ErrUnexpectedEOF), true},
		"clean EOF":         {io.EOF, false},
	} {
		if got := Transport(tc.err); got != tc.want {
			t.Errorf("%s: Transport = %v, want %v", name, got, tc.want)
		}
	}
}
