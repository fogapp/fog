package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"

	"gitea.lan/matthew/fog/internal/store"
)

// The think app as fog's own mechanic uses it (maintenance.ThinkLink): the
// household's models, and through them the frontier ones think holds keys
// for. Fog connects itself the way it connects an app, with think's
// fog-integration/1 offer, under its own name.
const (
	thinkApp      = "think"
	thinkOffer    = "compute"
	thinkSecret   = "THINK_API_KEY"
	thinkConsumer = "fog"
)

type thinkLink struct{ s *Server }

func (t thinkLink) app() *store.App {
	app, err := t.s.store.AppByName(thinkApp)
	if err != nil {
		return nil
	}
	return app
}

func (t thinkLink) Installed() bool { return t.app() != nil }

// Base is think's API on the fog network: the container fog calls for
// everything else, on the port think's offers are reached on. An app is
// given that address by name; fogd isn't on the network to resolve one.
func (t thinkLink) Base(ctx context.Context) (string, error) {
	app := t.app()
	if app == nil {
		return "", errors.New("think isn't installed")
	}
	ep := t.s.resolveApps(ctx, []store.App{*app})[0]
	if ep.Err != nil {
		return "", fmt.Errorf("think can't be reached: %w", ep.Err)
	}
	// Tests answer every port of an app from one local server.
	if t.s.appGrantEndpointFn != nil {
		return ep.Base, nil
	}
	port := t.s.integrations().OfferPort(app)
	u, err := url.Parse(ep.Base)
	if err != nil || port == 0 {
		return ep.Base, nil
	}
	u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
	return u.String(), nil
}

func (t thinkLink) Mint(ctx context.Context) (string, string, error) {
	app := t.app()
	if app == nil {
		return "", "", errors.New("think isn't installed")
	}
	id, secrets, err := t.s.integrations().MintFor(ctx, thinkConsumer, app, thinkOffer)
	if err != nil {
		return "", "", err
	}
	return id, secrets[thinkSecret], nil
}

func (t thinkLink) Revoke(ctx context.Context, id string) error {
	app := t.app()
	if app == nil {
		return nil
	}
	return t.s.integrations().RevokeFor(ctx, app, id)
}
