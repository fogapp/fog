// Package people holds the rules of the household directory: what a handle
// may look like, how an invite is encoded. Storage is internal/store; HTTP
// is internal/server.
package people

import (
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// InviteTTL is how long a join link stays live by default.
	InviteTTL = 7 * 24 * time.Hour
)

var handleRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{1,31}$`)

// reserved handles are ones fog itself uses or that would confuse addresses.
var reserved = map[string]bool{"fog": true, "system": true, "everyone": true, "here": true, "channel": true, "me": true, "join": true, "login": true}

var (
	ErrBadHandle      = errors.New("handle must be 2–32 characters: lowercase letters, digits, '.', '_' or '-'")
	ErrReservedHandle = errors.New("that handle is reserved")
	ErrBadRole        = errors.New("role must be member or guest")
)

// NormalizeHandle lowercases and validates a handle.
func NormalizeHandle(h string) (string, error) {
	h = strings.ToLower(strings.TrimSpace(h))
	if !handleRe.MatchString(h) {
		return "", ErrBadHandle
	}
	if reserved[h] {
		return "", ErrReservedHandle
	}
	return h, nil
}

// LookupHandle normalizes a handle for lookup only: syntax is checked, but
// reserved names pass, since fog's own bot is one of them.
func LookupHandle(h string) (string, error) {
	h = strings.ToLower(strings.TrimSpace(h))
	if !handleRe.MatchString(h) {
		return "", ErrBadHandle
	}
	return h, nil
}

// ValidDisplayName trims and bounds a display name; empty falls back to the
// handle at the call site.
func ValidDisplayName(n string) string {
	n = strings.TrimSpace(n)
	if utf8.RuneCountInString(n) > 64 {
		r := []rune(n)
		n = string(r[:64])
	}
	return n
}

// ValidEmail trims and checks an optional email address; "" is no address.
// It is shown as unverified until fog can send mail, and never used to find
// or link anyone (docs/signin-contract.md).
func ValidEmail(e string) (string, error) {
	e = strings.TrimSpace(e)
	if e == "" {
		return "", nil
	}
	a, err := mail.ParseAddress(e)
	if err != nil || a.Address != e || len(e) > 254 {
		return "", errors.New("that doesn't look like an email address")
	}
	return e, nil
}

// ValidRole accepts the roles the operator may hand out. Operator is never
// assignable: there is exactly one, and it is whoever set the box up.
func ValidRole(r string) (string, error) {
	switch r {
	case "", "member":
		return "member", nil
	case "guest":
		return "guest", nil
	}
	return "", ErrBadRole
}

// JoinPath is where an invite link lands in the SPA.
func JoinPath(secret string) string { return "/join/" + secret }
