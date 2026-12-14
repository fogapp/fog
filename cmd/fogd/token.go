package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"gitea.lan/matthew/fog/internal/config"
	"gitea.lan/matthew/fog/internal/server"
	"gitea.lan/matthew/fog/internal/store"
)

// tokenMain is `fogd token …`: admin tokens (docs/admin-contract.md) minted,
// listed and revoked from the box's own shell, beside the running daemon.
// Whoever can write fog's database already owns the box, so this asks for
// nothing more; it is how a server no browser has ever opened gets its
// first token. The database is opened as it is, never migrated
// (store.OpenBeside).
func tokenMain(args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "fogd token:", err)
		return 1
	}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	open := func() (*store.Store, error) { return store.OpenBeside(config.FromEnv().DBPath()) }
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("fogd token create", flag.ContinueOnError)
		fs.SetOutput(stderr)
		name := fs.String("name", "", "what holds the token, e.g. ci")
		scope := fs.String("scope", store.AdminScopeWrite, "read or write")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		*name = strings.TrimSpace(*name)
		if *name == "" || len(*name) > 40 {
			return fail(errors.New("--name is required, at most 40 characters"))
		}
		if *scope != store.AdminScopeRead && *scope != store.AdminScopeWrite {
			return fail(errors.New(`--scope must be "read" or "write"`))
		}
		st, err := open()
		if err != nil {
			return fail(err)
		}
		defer st.Close()
		token, digest := server.NewAdminToken()
		if _, err := st.CreateAdminToken(*name, digest, *scope); errors.Is(err, store.ErrNameTaken) {
			return fail(fmt.Errorf("a token named %s already exists", *name))
		} else if err != nil {
			return fail(err)
		}
		st.Audit("shell", "admin.token.create", *name, store.AuditDetail(map[string]any{"scope": *scope}))
		// The token alone on stdout, so a script can capture it.
		fmt.Fprintln(stdout, token)
		fmt.Fprintf(stderr, "Admin token %q (%s). It is not shown again.\n", *name, *scope)
		return 0
	case "list":
		st, err := open()
		if err != nil {
			return fail(err)
		}
		defer st.Close()
		tokens, err := st.ListAdminTokens()
		if err != nil {
			return fail(err)
		}
		for _, t := range tokens {
			used := t.LastUsedAt
			if used == "" {
				used = "never used"
			}
			fmt.Fprintf(stdout, "%s\t%s\tcreated %s\t%s\n", t.Name, t.Scope, t.CreatedAt, used)
		}
		return 0
	case "revoke":
		if len(args) != 2 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		st, err := open()
		if err != nil {
			return fail(err)
		}
		defer st.Close()
		tokens, err := st.ListAdminTokens()
		if err != nil {
			return fail(err)
		}
		for _, t := range tokens {
			if t.Name == args[1] {
				if err := st.DeleteAdminToken(t.ID); err != nil {
					return fail(err)
				}
				st.Audit("shell", "admin.token.revoke", t.Name, "")
				return 0
			}
		}
		return fail(fmt.Errorf("no token named %s", args[1]))
	}
	fmt.Fprintf(stderr, "fogd token: unknown command %q\n%s", args[0], usage)
	return 2
}
