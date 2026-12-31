// le-fi: send/receive a file between two computers, directly when their
// networks allow it and through a le-fi server when they don't.
//
// See `le-fi -h` (or just run it with nothing piped) for full usage.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"le-fi/internal/core"
)

func main() {
	args := os.Args[1:]

	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		printHelp()
		os.Exit(0)
	}

	args, password, _, err := extractPassword(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	args, qr, err := extractQRMode(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	args, private := extractPrivate(args)
	core.SetHighPrivacy(private)

	args, server, err := extractServer(args)
	if err == nil {
		err = core.SetServer(server)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	stdinPiped := !term.IsTerminal(int(os.Stdin.Fd()))
	stdoutPiped := !term.IsTerminal(int(os.Stdout.Fd()))

	switch len(args) {
	case 0:
		os.Exit(dispatchNoArgs(stdinPiped, stdoutPiped, password, qr))
	case 1:
		os.Exit(dispatchOneArg(args[0], stdinPiped, stdoutPiped, password, qr))
	case 2:
		os.Exit(dispatchTwoArgs(args[0], args[1], password))
	default:
		printHelp()
		os.Exit(1)
	}
}

// dispatchNoArgs handles `le-fi`, `le-fi > out`, and `le-fi < file`.
func dispatchNoArgs(stdinPiped, stdoutPiped bool, password string, qr qrMode) int {
	switch {
	case !stdinPiped && !stdoutPiped:
		// Bare invocation, nothing piped either way - almost certainly
		// someone just running it to see what it does, not an actual
		// transfer. Show help instead of silently opening a channel.
		printHelp()
		return 0
	case stdoutPiped && !stdinPiped:
		return runReceiveServer(password, qr)
	case stdinPiped && !stdoutPiped:
		return runSendFromStdin(password, qr)
	default:
		fmt.Fprintln(os.Stderr, "error: both stdin and stdout are redirected - not sure whether to send or receive.")
		fmt.Fprintln(os.Stderr, "Use 'le-fi > out' to receive, or 'le-fi < file' to send.")
		return 1
	}
}

// dispatchOneArg handles `le-fi filetosend`, `le-fi directory/`,
// `le-fi <channel> > out`, and `le-fi <channel> < file`.
func dispatchOneArg(arg string, stdinPiped, stdoutPiped bool, password string, qr qrMode) int {
	if info, err := os.Stat(arg); err == nil {
		if info.IsDir() {
			return runSendFromDirectory(arg, password, qr)
		}
		return runSendFromFile(arg, password, qr)
	}

	// Doesn't exist as a local path - treat it as a channel to connect to.
	channel := channelName(arg)
	switch {
	case stdoutPiped:
		return runClientReceive(channel, password)
	case stdinPiped:
		return runClientSend(channel, os.Stdin, "", password)
	default:
		fmt.Fprintf(os.Stderr, "error: %q isn't a file or directory here, and no direction was given.\n", arg)
		fmt.Fprintf(os.Stderr, "Use 'le-fi %s > out' to receive from that channel, or 'le-fi %s < file' to send to it.\n", arg, arg)
		return 1
	}
}

// dispatchTwoArgs handles `le-fi <channel> filetosend`.
func dispatchTwoArgs(channel, path, password string) int {
	channel = channelName(channel)
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error opening file:", err)
		return 1
	}
	defer f.Close()
	return runClientSend(channel, f, filepath.Base(path), password)
}

// channelName takes a link as well as the name itself.
func channelName(arg string) string {
	if name := core.ParseChannel(arg); name != "" {
		return name
	}
	return arg
}

// extractServer pulls --server out of args. LEFI_SERVER is used without it.
func extractServer(args []string) (rest []string, server string, err error) {
	server = os.Getenv(core.EnvServer)
	for i := 0; i < len(args); i++ {
		value, isFlag := strings.CutPrefix(args[i], "--server=")
		if args[i] == "--server" {
			isFlag, value = true, ""
			if i+1 < len(args) {
				i++
				value = args[i]
			}
		}
		if !isFlag {
			rest = append(rest, args[i])
			continue
		}
		if value == "" {
			return nil, "", errors.New("--server needs an address after it, e.g. --server " + core.DefaultServer)
		}
		server = value
	}
	return rest, server, nil
}

// extractPrivate pulls --private out of args. LEFI_PRIVATE turns it on too.
func extractPrivate(args []string) (rest []string, on bool) {
	switch strings.ToLower(os.Getenv(core.EnvPrivate)) {
	case "", "0", "false":
	default:
		on = true
	}
	for _, a := range args {
		if a == "--private" {
			on = true
		} else {
			rest = append(rest, a)
		}
	}
	return rest, on
}

func printHelp() {
	fmt.Print(`le-fi - send or receive a file across NATs, no port forwarding

USAGE:
  Receive a file, waiting for someone to push it to you:

      le-fi > received_file.bin

  Opening the printed link in a browser shows a drop-zone page the other
  person can use even without any of this - drag a file on, done.

  Send a file, waiting for someone to pull it from you:

      le-fi < file_to_send.bin
      le-fi file_to_send.bin
      le-fi a_directory/            (streamed as a .tar.gz)

  The printed link can also just be opened directly in a browser to
  download the file.

  If you already have a channel name from the other party:

      le-fi <channel-name> > out.bin          receive from them
      le-fi <channel-name> < file_to_send.bin  send to them
      le-fi <channel-name> file_to_send.bin    (same, no piping needed)

  Get the direction backwards? le-fi will tell you and suggest the fix.

  Require a password to download what you send, or to upload to you:

      le-fi file_to_send.bin -p <password>
      le-fi -p <password> > received_file.bin

  Opening the link asks for a login, any username is accepted.
  A wrong password doesn't end the transfer, the other side can retry.
  Use a password-protected channel:

      le-fi <channel-name> > out.bin              (asks for the password)
      le-fi <channel-name> -p <password> > out.bin
      le-fi <channel-name> -p <password> < file_to_send.bin

FLAGS:
  -p, --password <password>
                Without a channel name: require this password from
                the other side.
                With a channel name: use this password, if omitted
                le-fi asks for it.
  --qr <mode>   How to show the link as a QR code:
                  auto    the best one the terminal supports (default)
                  kitty   image, kitty graphics protocol
                  iterm   image, iTerm2 inline images
                  sixel   image, sixel
                  utf8    block characters
                  ascii   plain characters
                  none    no QR code
  --server <address>
                The le-fi server to use, instead of le-fi.petedoes.it.
                Both ends need the same one.
  --private     Don't show the other side your IP addresses, user and
                computer name. Everything goes through the server, so
                it's slower, and whoever runs the server can read it.
  -h, --help    Show this help and exit.

ENVIRONMENT:
  LEFI_QR       Same as --qr, which wins when both are given.
  LEFI_SERVER   Same as --server, which wins when both are given.
  LEFI_PRIVATE  Set to 1 for --private.

The two ends find each other through the server, then connect directly,
over the local network or the internet. The file goes through the server
only when there's no direct way, when either end uses --private, or when
the other end uses curl or wget.
`)
}
