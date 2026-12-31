# le-fi

Sends or receives a file (or a directory) between two devices, also when
both are behind NAT. The data goes directly from one to the other whenever
their networks allow it, and through a le-fi server when they don't. The
other side can use a browser, curl or wget, so only one of them needs le-fi.

## Installing

### Linux

Grab `le-fi-<tag>-linux-<arch>.zip` from
[Releases](https://git.piesekpokojowy.uk/Hitori/le-fi/releases).

### macOS

Homebrew is recommended - a downloaded binary will likely get
blocked by Gatekeeper (see the macOS section below for why):

```bash
brew tap HitoriSensei/le-fi
brew trust HitoriSensei/le-fi
brew install le-fi
```

Or grab the `darwin-amd64`/`darwin-arm64` zip from Releases and clear the
quarantine flag before using it: `xattr -d com.apple.quarantine le-fi`.

### Android

Grab `le-fi-<tag>-android.apk` from
[Releases](https://git.piesekpokojowy.uk/Hitori/le-fi/releases). Needs
Android 10 or newer.

## Build

```bash
go build -o le-fi .
```

Release builds add size/speed flags:

```bash
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o le-fi .
```

`-s -w` strips debug symbols (~30% smaller), `-trimpath` drops local
filesystem paths from the binary, `CGO_ENABLED=0` gives a fully static
binary with no libc dependency.

Requires Go 1.26+ (or just a modern Go with `GOTOOLCHAIN=auto`, the
default since Go 1.21 — it'll fetch 1.26 for you automatically).

## Usage

Run `./le-fi -h` (or `--help`) any time for this from the binary itself.
Running it bare with no arguments and nothing piped either way also shows
this help instead of silently opening a channel.

### Receive a file

```bash
le-fi > out.bin
```

Waits for someone to push a file to you. Prints a curl/wget command, a
`le-fi` command, and a plain link that opens a full-page drop zone in a
browser - drag a file on, done, no tooling needed on their end at all.
The drop zone shows your username@hostname so whoever's sending knows
who they're sending to.

Single-shot: closes after one transfer attempt, successful or not.

### Send a file

```bash
le-fi < file_to_send.bin      # from a pipe
le-fi file_to_send.bin        # from a path, real filename used
le-fi a_directory/            # streamed as a .tar.gz, no temp file
```

Waits for someone to pull the file from you - a curl/wget download, a
browser opening the link directly, or another `le-fi` on the other end.

Sending a real file or directory **stays up and waits for a retry** if a
transfer drops mid-way; it only closes after one actually succeeds (the
directory case just re-runs the `tar.gz` streaming from scratch).

Piped stdin is the one exception: it's streamed straight through with
nothing buffered to disk or memory, so a dropped connection has nothing
left to retry from - the process just reports the failure and exits.

### Password-protect a send

You can add a plaintext password to a send:

```bash
le-fi file_to_send.bin -p <password>
```

In this mode, opening the link asks for a login (HTTP basic auth), where any username
is accepted and only the password is checked. 

A wrong password **doesn't** end the send, so the other side can try as
many times as they need, and that includes piped stdin, since a failed
login doesn't count as its one attempt.

`le-fi` on the receiving end asks for the password on the terminal, or
takes it from `-p`:

```bash
le-fi <channel-name> > out.bin               # asks for the password
le-fi <channel-name> -p <password> > out.bin
```

When there's no terminal to ask on and no `-p`, or the password is wrong,
the receive command fails and the sender keeps waiting for another try.

### Password-protect a receive

You can add a password to a receive the same way:

```bash
le-fi -p <password> > out.bin
```

In this mode, both the drop-zone page and the upload itself ask for a
login, again with any username accepted. A wrong password **doesn't** use
up the single transfer, so the other side can keep trying.

`le-fi` on the sending end asks for the password before it starts
sending, or takes it from `-p`:

```bash
le-fi <channel-name> < file_to_send.bin                # asks for the password
le-fi <channel-name> -p <password> < file_to_send.bin
```

When there's no terminal to ask on and no `-p`, or the password is wrong,
the send command fails before reading anything from the file or stdin, and
the receiver keeps waiting.

### QR code

le-fi also shows the link as a QR code, which the [Android app](#android-app)
or any phone camera can scan. It uses the best way your terminal supports: an
image, then block characters, then plain ASCII, and skips the code when it
wouldn't fit in the window.

You can choose it yourself with `--qr`, or with the `LEFI_QR` environment
variable (`--qr` wins when both are given):

```bash
le-fi file_to_send.bin --qr none
LEFI_QR=utf8 le-fi > out.bin
```

- `auto` - the best one the terminal supports (default)
- `kitty` - an image, with the kitty graphics protocol
- `iterm` - an image, with iTerm2 inline images
- `sixel` - an image, with sixel
- `utf8` - block characters
- `ascii` - plain characters
- `none` - no QR code

### Talk to a channel you already have

```bash
le-fi <channel-name> > out.bin           # pull from them
le-fi <channel-name> < file_to_send.bin  # push to them
le-fi <channel-name> file_to_send.bin    # same, no piping needed
```

Get the direction backwards - e.g. try to push to something that's
actually offering to send - and le-fi detects it (via a response header
both ends set) and tells you the fix instead of failing silently:

```
The other end is offering to SEND a file, not receive one.
Did you mean: le-fi <channel-name> > out.bin
...or just open https://le-fi.petedoes.it/<channel-name> in a browser.
```

The channel name can also be the whole link. The tool exits automatically
once a transfer is fully resolved, and closes the channel.

### Use another server

The links point to `le-fi.petedoes.it` by default. `--server`, or the
`LEFI_SERVER` environment variable, changes that to
[your own server](https://git.petedoes.it/Hitori/le-fi-server) (`--server` wins when both are given):

```bash
le-fi file_to_send.bin --server le-fi.example.com
LEFI_SERVER=le-fi.example.com le-fi > out.bin
```

Both sides need the same server. Browsers, curl and wget get it from the
link.

### Privacy

By default the other side can find out your IP addresses, as that's how the
devices connect directly, and sees your username and computer name (the
device's name on Android) when you're receiving. `--private`, or
`LEFI_PRIVATE=1`, hides all of that:

```bash
le-fi file_to_send.bin --private
LEFI_PRIVATE=1 le-fi > out.bin
```

The devices don't exchange addresses then, STUN servers and the router aren't
asked for anything, and all data goes through the server. It's enough that
one side does it. In the app and on the web page, turn "Allow direct
connections" off. The page connects as soon as a link is opened, so do it at
the server's address first (the browser remembers it).

**Note:** the server can read what goes through it, so this hides you
from the other side, not from the server. Encrypt the file first if you don't
trust the server.

## How the devices connect

The device that opens a channel stays connected to the server over HTTPS,
which gives the channel its link. When someone opens it (and gives the
password, if there's one), the two devices exchange their addresses through
the server and try to connect directly with
WebRTC: in the local network, over IPv6, through both NATs (their public
addresses come from STUN), and through a port that the router forwards with
UPnP or NAT-PMP. If nothing works in 7s, the transfer goes through the
server.

- Browsers connect directly too, with the page that the link opens.
- curl and wget can't do WebRTC, so their transfers always go through the
  server.
- A direct connection isn't possible when a network blocks UDP, or when both
  sides are behind NATs that use a different port for each destination
  (symmetric NAT, common in mobile networks) and no port can be forwarded.
- The two devices learn each other's IP addresses: the public ones, the local
  ones, and those of a VPN and outside of it, as every network interface is
  tried. Browsers hide the local ones. See [Privacy](#privacy).
- STUN servers see the IP address of everyone who tries a direct connection.
- Every connection is encrypted, but what goes through the server can be read
  by whoever runs it. They also could get in the middle of a direct
  connection, as the server is what introduces the devices to each other. If
  you don't trust the server, encrypt the file first, e.g.
  `age -r <key> file | le-fi`.

## Android app

The app sends and receives the same way as the command line version, and
the two work with each other.

To send, choose files or a folder, or share them to le-fi from another
app. "Create a link" shows the link as a QR code, so the other side can
just scan it with their camera, no le-fi needed. A single file is sent as it
is, a folder or more than one file goes as a `.tar.gz`.

To receive, scan a QR code or type the channel name from the other side.
"Create a link to receive" works like `le-fi > out.bin`: the link opens the
drop zone, and shows up as a QR code too. Received files are saved to
Downloads.

"Send to a channel" sends to someone who is already waiting with
`le-fi > out.bin`.

"Allow direct connections" and "Server" are at the bottom of the screen.
Turning the first one off works like `--private`, the other is `--server`.

Transfers keep running with the app in the background, one at a time.
Android 15 and newer limits this to 6h a day.

## Testing

```bash
go test ./...
```

Two env vars, for tests and local debugging - not for real transfers,
since they skip the server entirely:

- `LEFI_LOCAL=1` - talk plain HTTP over localhost. The
  sender's positional argument becomes `host:port` instead of a channel
  name (e.g. `le-fi 127.0.0.1:9000 < file`).
- `LEFI_PORT=<port>` - receiver binds this exact port instead of a random
  one.

`LEFI_DEBUG=1` makes le-fi print whether it got a direct connection to the
channel it connects to.

The tests have a small server of their own. `LEFI_TEST_SERVER` runs them
with a real [le-fi-server](https://git.petedoes.it/Hitori/le-fi-server):

```bash
(cd ../le-fi-server && go build)
LEFI_TEST_SERVER=$PWD/../le-fi-server/le-fi-server go test ./internal/core
```

Tests spawn the real binary as a subprocess with a genuine pseudo-terminal
attached to whichever stream needs to look interactive (stdin for
receive-like modes, stdout for send-like modes) rather than piped -
matching what a real shell invocation looks like, which the dispatch
logic in `main.go` depends on to tell the six usage patterns apart.
`github.com/creack/pty` provides that; it's a test-only dependency and
never gets linked into the shipped binary.

`.gitea/workflows/test.yml` runs `go vet` and `go test -race` on every
push to `main`, then builds the actual release-flagged binary
(`CGO_ENABLED=0 -trimpath -ldflags="-s -w"`) and re-runs the whole suite
against that real artifact via `LEFI_TEST_BIN=<path> go test ./...`.

The Android app has its own tests, which need a device or an emulator:

```bash
cd android && ./gradlew connectedDebugAndroidTest
```

## Building the Android app

Needs Go, a JDK (17 or newer) and the Android SDK with NDK 28.2.13676358,
with `ANDROID_HOME` pointing at the SDK.

```bash
./android/build-lib.sh
cd android && ./gradlew assembleDebug
```

`build-lib.sh` builds the Go code into `android/app/libs/lefi.aar` with
gomobile, for ARM phones by default. For an x86_64 emulator, run
`./android/build-lib.sh android/amd64`.

The app and the command line version share `internal/core`, and `mobile` is
the part of it that the app can call.

## macOS

Newer macOS versions will very likely block a downloaded release binary
outright. Gatekeeper requires software to be notarized through a paid
Apple Developer ID ($99/year) before it'll run without a warning, and
this project isn't paying Apple for that - see Installing above for the
Homebrew/`xattr` workarounds.

## Homebrew

Formula installs never set the quarantine attribute Gatekeeper checks for,
so macOS's Apple-signing question doesn't come up at all for this path.

The formula updates automatically on every release. Install command is
in the Installing section above.

## Releases

Pushing a tag matching `v*` (e.g. `git tag v0.1.0 && git push origin v0.1.0`)
triggers `.gitea/workflows/release.yml`, which builds `linux/amd64`,
`linux/arm64`, `darwin/amd64`, and `darwin/arm64` (all cross-compiled on
`ubuntu-latest` — Go needs no per-target toolchain for these) and publishes
each as its own release asset:

- `le-fi-<tag>-linux-amd64.zip`
- `le-fi-<tag>-linux-arm64.zip`
- `le-fi-<tag>-darwin-amd64.zip`
- `le-fi-<tag>-darwin-arm64.zip`

Each zip contains the binary plus `USER_GUIDE.txt`.

It also adds `le-fi-<tag>-android.apk`, when the repo has these Actions
secrets:

- `ANDROID_KEYSTORE` - a keystore file in base64, with a key named `le-fi`
- `ANDROID_KEYSTORE_PASSWORD` - its password

This makes a new one:

```bash
keytool -genkeypair -keystore le-fi.jks -alias le-fi -keyalg RSA -keysize 4096 -validity 10000 -dname "CN=le-fi"
base64 -w0 le-fi.jks
```

**Keep a copy of the keystore and its password.** Android installs an update
only when it's signed with the same key, so without it everyone would have to
uninstall the app first.

The release description is made of the commit messages since the previous tag.

The darwin builds are unsigned and unnotarized - see the macOS section
above.

Windows isn't built yet.

## Telemetry

None, by design. The server logs only how much data went through it.

## Notes / limitations

- One transfer per run, then it exits — except sending a real file or
  directory (`le-fi file`, `le-fi dir/`), which stays up and waits for a
  retry if an attempt drops mid-transfer, only closing after one
  actually succeeds. Piped stdin (`le-fi < file`) doesn't retry - nothing
  is buffered, so there's nothing left to retry from once a drop happens.
  Run it again for another transfer either way (new random channel name
  each time).
- No auth on the endpoint while the channel is open unless `-p` is used, so
  anyone who learns the URL before the transfer finishes could push data
  to it, or pull the file that's being sent. Fine for a
  quick ad-hoc handoff between two parties who already know the address,
  not something to leave running unattended.
- The `-p` password is a command line argument, so other users on the
  same machine can see it in `ps` while le-fi runs.
- When the connection to the server drops, le-fi gets the same channel back
  for up to 5 minutes. A direct transfer that's already running isn't
  affected.
- Safari on iOS and private windows can keep a download in memory until it's
  complete, so very large files can fail there.
