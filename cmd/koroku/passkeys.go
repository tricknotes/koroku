package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/tricknotes/koroku/internal/config"
	"github.com/tricknotes/koroku/internal/store"
)

const resetPasskeysUsage = `Usage: koroku reset-passkeys [-config path] <github login>
       koroku reset-passkeys [-config path] -id <github user id>

Deletes every passkey of a user who lost them all and ends the user's
sessions. After the next login the user confirms dangerous operations with
GitHub again and can register new passkeys (ARCHITECTURE 10.13). koroku may
keep running. Needs root, like the database it changes.

Flags:
`

// resetPasskeys implements `koroku reset-passkeys`.
func resetPasskeys(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("reset-passkeys", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprint(stderr, resetPasskeysUsage)
		flags.PrintDefaults()
	}
	configPath := flags.String("config", config.DefaultPath, "path to config.toml")
	id := flags.Int64("id", 0, "GitHub user ID, when two users registered under one login")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if (flags.NArg() == 1) == (*id != 0) || flags.NArg() > 1 {
		flags.Usage()
		return errors.New("a GitHub login or -id is required")
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	// Opening for writing migrates the schema, which must be left to the
	// restart of koroku itself: this refuses a database of another version.
	ro, err := store.OpenReadOnly(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	if err := ro.Close(); err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	users, err := st.PasskeyUsers(ctx)
	if err != nil {
		return err
	}
	var found []store.PasskeyUser
	var known []string
	for _, u := range users {
		known = append(known, fmt.Sprintf("%s (id %d)", u.Login, u.GitHubUserID))
		if u.GitHubUserID == *id || (*id == 0 && strings.EqualFold(u.Login, flags.Arg(0))) {
			found = append(found, u)
		}
	}
	switch {
	case len(users) == 0:
		return errors.New("nobody has a passkey")
	case len(found) == 0:
		return fmt.Errorf("no such user has a passkey; users with passkeys: %s", strings.Join(known, ", "))
	case len(found) > 1:
		return fmt.Errorf("several users registered passkeys as %s, choose one with -id: %s",
			flags.Arg(0), strings.Join(known, ", "))
	}
	user := found[0]
	n, err := st.ResetPasskeys(ctx, user.GitHubUserID)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Deleted %d passkey(s) of %s (id %d) and ended the user's sessions.\n",
		n, user.Login, user.GitHubUserID)
	return nil
}
