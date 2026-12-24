//go:build !linux

package lanlease

import "errors"

func dial(string) (Conn, error) {
	return nil, errors.New("leasing an address from the router needs Linux")
}
