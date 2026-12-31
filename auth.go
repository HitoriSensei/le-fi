package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	"le-fi/internal/core"
)

// errNoPasswordValue is returned when -p is the last argument.
var errNoPasswordValue = errors.New("-p needs a password after it, e.g. 'le-fi file.txt -p hunter2'")

// extractPassword pulls `-p <pw>`, `--password <pw>` and
// `--password=<pw>` out of args, wherever they appear, and returns the
// remaining positional args. set reports whether a password flag was
// given at all.
func extractPassword(args []string) (rest []string, password string, set bool, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-p" || a == "--password":
			if i+1 >= len(args) {
				return nil, "", false, errNoPasswordValue
			}
			password, set = args[i+1], true
			i++
		case strings.HasPrefix(a, "--password="):
			password, set = strings.TrimPrefix(a, "--password="), true
		default:
			rest = append(rest, a)
		}
	}
	if set && password == "" {
		return nil, "", false, errors.New("the password given with -p can't be empty")
	}
	return rest, password, set, nil
}

// promptPassword asks for a password on the controlling terminal, with
// echo off. It goes through /dev/tty rather than stdin/stderr because a
// receiving le-fi always has stdout redirected and may well have stdin
// redirected too. Returns an error when there's no terminal to ask on
// (cron, CI, ssh without a tty, ...).
func promptPassword(prompt string) (string, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", fmt.Errorf("no terminal to ask for a password on: %w", err)
	}
	defer tty.Close()
	if !term.IsTerminal(int(tty.Fd())) {
		return "", errors.New("no terminal to ask for a password on")
	}
	fmt.Fprint(tty, prompt)
	pw, err := term.ReadPassword(int(tty.Fd()))
	fmt.Fprintln(tty)
	if err != nil {
		return "", err
	}
	return string(pw), nil
}

// maxPasswordPrompts is how many times le-fi asks for the password before
// giving up. The other end keeps waiting either way, so a fresh run can
// always try again.
const maxPasswordPrompts = 3

// resolvePassword probes the other end with HEAD requests until it's either not
// password-protected or accepts the password, which comes from -p when
// given and from a terminal prompt otherwise. HEAD never starts a
// transfer, so wrong passwords cost the other end nothing.
//
// wantRole is the X-Le-Fi-Role the other end should have. On a mismatch
// it returns straight away and lets the real request report the wrong
// direction, rather than asking for a password that's of no use.
// usage is the command line shown when there's no terminal to ask on.
// Once the password is fine it moves to a direct connection, if possible.
// Returns the password to use and false when le-fi should exit with an
// error (already printed).
func resolvePassword(ctx context.Context, peer *core.Peer, password, wantRole, usage string) (string, bool) {
	fromFlag := password != ""
	for prompts := 0; ; {
		role, unauthorized, err := peer.Probe(ctx, password)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error connecting:", err)
			return "", false
		}
		if role != wantRole {
			return password, true
		}
		if !unauthorized {
			peer.GoDirect(ctx, password)
			if os.Getenv("LEFI_DEBUG") != "" {
				fmt.Fprintln(os.Stderr, "direct connection:", peer.Direct())
			}
			return password, true
		}

		switch {
		case fromFlag:
			fmt.Fprintf(os.Stderr, "Wrong password (from -p). The %s is still waiting, run again with the correct one.\n", wantRole)
			return "", false
		case prompts >= maxPasswordPrompts:
			fmt.Fprintf(os.Stderr, "Wrong password. The %s is still waiting, run again to retry.\n", wantRole)
			return "", false
		}
		if prompts > 0 {
			fmt.Fprintln(os.Stderr, "Wrong password, try again.")
		}
		pw, perr := promptPassword("The other end is password-protected. Password: ")
		if perr != nil {
			fmt.Fprintln(os.Stderr, "The other end is password-protected and there's no terminal to ask for the password.")
			fmt.Fprintf(os.Stderr, "Use: %s\n", usage)
			return "", false
		}
		password = pw
		prompts++
	}
}
