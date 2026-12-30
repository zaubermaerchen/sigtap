# sigtap

`sigtap` turns the Unix signals it receives into JSONL lines on standard output.

It is a "sensor" for the [pipeline tools](https://github.com/zaubermaerchen/docs/blob/main/pipeline-tools/README.md): signals sent from outside a pipeline become a stream that the other tools can consume. It is also a reference implementation of the pipeline tools [interface specification](https://github.com/zaubermaerchen/docs/blob/main/pipeline-tools/interface-spec.md).

The full specification is [docs/SPEC.md](docs/SPEC.md) (in Japanese).

## Example: a heartbeat watchdog

```sh
sigtap --pidfile "$XDG_RUNTIME_DIR/heartbeat.pid" USR1 \
  | pipewisp --idle 30s --on-idle 'alert.sh'

# In the monitored process (inside its work loop)
kill -USR1 "$(cat "$XDG_RUNTIME_DIR/heartbeat.pid")" 2>/dev/null || :
```

The monitored process sends `SIGUSR1` as a heartbeat, `sigtap` turns each one into a line, and [pipewisp](https://github.com/zaubermaerchen/pipewisp) runs `alert.sh` when no line arrives for 30 seconds.

This detects silence only after the first heartbeat has arrived and while pipewisp keeps reading. A late notification (see [Coalescing](#coalescing)) still resets pipewisp's timer. If you need monitoring from startup, or need to ignore stale notifications, use a downstream step that checks `timestamp` against a deadline.

Signals suit heartbeats well:

- Sending never blocks. `kill` fails immediately with `ESRCH` if nobody is listening, so a stalled watchdog cannot stall the monitored process.
- Anything that can run `kill` can send one: shell scripts, cron, systemd hooks.
- Coalescing is harmless. Only "did one arrive recently?" matters.

## Install

### Homebrew

```sh
brew install zaubermaerchen/tap/sigtap
```

### Release archives

Each [GitHub release](https://github.com/zaubermaerchen/sigtap/releases) provides `tar.gz` archives for Linux (amd64, arm64, armv6) and macOS (amd64, arm64), together with a `SHA256SUMS` file. Windows is not supported.

For releases after `v0.1.0`, verify the archive's build provenance with the
GitHub CLI before extracting it. Set `tag` to the expected release tag
(including the leading `v`) and adjust the platform in this Linux example.

```sh
archive="sigtap_${tag}_linux_amd64.tar.gz"
gh attestation verify "$archive" \
  --repo zaubermaerchen/sigtap \
  --source-ref "refs/tags/$tag" \
  --signer-workflow zaubermaerchen/sigtap/.github/workflows/release.yml
```

If you know the expected commit, set `commit` to its full SHA and add
`--source-digest "$commit"` to the command.

### From source

```sh
go install github.com/zaubermaerchen/sigtap/cmd/sigtap@latest
```

Go 1.22 or later. Unix-like systems only (Linux, macOS, ...).

## Usage

```
sigtap [--pidfile PATH] [--events-fd N] [--] SIGNAL...
sigtap -h | --help
sigtap --version
sigtap --describe
```

`SIGNAL` is `USR1`, `SIGUSR1`, `USR2` or `SIGUSR2` (uppercase; numbers are not accepted). At least one is required, and each signal may be given only once.

`-h` and `--help` show help wherever they appear before `--`. To use such a path as the PID file, write it as `--pidfile=PATH` (for example `--pidfile=-h`).

| Option | Description |
|---|---|
| `--pidfile PATH` | Publish the PID of `sigtap` at `PATH` once it is ready to receive signals, and remove it on exit. Fails (exit 2) if anything already exists at `PATH`. |
| `--events-fd N` | Write lifecycle events (`ready`, `shutdown`) as JSONL to file descriptor `N` (3 to 2147483647; best-effort, see below). Not available on OpenBSD or AIX. |
| `-h`, `--help` | Show help and exit. |
| `--version` | Show the version and exit. |
| `--describe` | Print a JSON description of the command (capabilities, outputs, exit statuses) and exit. |

### Output

Standard output carries only `signal` records, one per line:

```json
{"event":"signal","timestamp":"2026-12-09T01:23:45.678901234Z","signal":"USR1"}
```

`timestamp` is the time `sigtap` received the signal (UTC, RFC 3339 with up to nanosecond precision; trailing zeros of the fraction are omitted), not the time the line was written. Judge freshness by `timestamp`, not by when the line arrives.

### Coalescing

Receiving and writing are decoupled, so a slow reader never stops `sigtap` from receiving signals:

- The line being written is never changed.
- At most one notification per signal waits to be written. A newer signal of the same kind replaces the waiting one (keeping the newer timestamp). Different signals do not affect each other.
- Waiting notifications are written oldest first.

The number of lines is therefore not the number of signals sent. The kernel and the Go runtime also coalesce signals.

### Readiness

What happens to a signal sent before `sigtap` is ready is not guaranteed: it may be ignored, and very early during startup `SIGUSR1`/`SIGUSR2` may even terminate the process. `sigtap` is ready when the PID file exists (`--pidfile`) or when the `ready` event has been written (`--events-fd`). Wait for one of them, and send signals to the PID read from the PID file.

### PID file (`--pidfile`)

The PID file is created and removed with [lapid](https://github.com/zaubermaerchen/lapid):

- The directory must be writable only by the user running `sigtap` (and root). In a directory others can write to, such as `/tmp`, another user can replace the file, and the guarantees below no longer hold. Use `RuntimeDirectory=` (systemd), `/run`, or `$XDG_RUNTIME_DIR`.
- An existing file at the path is never overwritten. If a previous run left the file behind (for example after `SIGKILL`), the next start exits with status 2 until you remove it.
- On exit, the file is removed only if it is still the one `sigtap` created.
- The PID in a leftover file may have been reused by an unrelated process. Do not send signals to the PID in a file that may be stale.

The parent directory is not created.

### Events (`--events-fd`)

```json
{"event":"ready","timestamp":"...","pid":12345,"signals":["USR1"]}
{"event":"shutdown","timestamp":"...","reason":"signal","signal":"TERM"}
```

`reason` is `signal` (with `signal` set to `TERM`, `INT` or `HUP`), `broken-pipe` or `io-error`.

The descriptor must be a FIFO or socket opened for writing with `O_NONBLOCK` already set; otherwise `sigtap` exits with status 2. Event writes never block: if a write fails, events are disabled and a single warning is printed on standard error. `sigtap` keeps running. `sigtap` does not change the status flags (such as `O_NONBLOCK`) of the descriptor it is given; it sets close-on-exec on it.

`--events-fd` is not supported on OpenBSD or AIX: it is rejected with exit status 2 there.

### Termination

| Cause | Behavior |
|---|---|
| `SIGTERM`, `SIGINT`, `SIGHUP` | Writes the `shutdown` event, removes the PID file without waiting for standard output, then terminates by the same signal. |
| Reader of standard output closed | Exits 0 at the next write. Until then the PID file may remain. |
| Other write error on standard output | Exits 1. |

Termination signals do not wait for standard output, so a notification taken for writing just before cleanup started may still be written, or be cut off. Warnings on standard error (for example, a failure to remove the PID file) may be lost when `sigtap` ends by a signal.

If several causes overlap, the first one to start cleanup decides how `sigtap` ends.

`sigtap` never reads standard input.

### Exit status

| Status | Meaning |
|---|---|
| 0 | The reader of standard output went away, or a metadata option (`--help`, `--version`, `--describe`) |
| 1 | Write error on standard output other than a broken pipe |
| 2 | Invalid arguments, unsupported OS, PID file creation failure, or an unusable `--events-fd` |
| signal | Terminated by `SIGTERM`, `SIGINT` or `SIGHUP` |

## Non-goals

`sigtap` does not count signals, apply thresholds or time windows, detect idleness, run commands, or identify the sender. Combine it with other tools for those.

## License

[MIT](LICENSE)
