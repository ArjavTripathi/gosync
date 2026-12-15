# GoSync

GoSync keeps a folder in sync across macOS, Windows and Linux. Each desktop runs a Go agent that watches the folder, so files can be edited in any app. An always-on server replica relays changes between devices and serves a read-only file browser that works on a phone.

Distributed Systems term project.

## Quick start

```sh
go build -o gosync .

# on the always-on machine
GOSYNC_TOKEN=change-me ./gosync serve -addr :8080 -data ./gosync-server

# on each device, inside the folder to sync
gosync init
gosync remote http://server:8080 -token change-me
gosync run
```

Open `http://server:8080/?token=change-me` in any browser (including Brave on iPhone) to browse files. PDFs open in the built-in reader, which syncs your reading position across devices. Add `&device=iPad` to a reader URL once to name the device.

| Command | What it does |
|---|---|
| `init` | Creates `.gosync/`, assigns a replica ID and stores every existing file as a blob |
| `scan` | Records local changes and prints A/M/D |
| `status` | Replica, server, HEAD/SYNCED roots, cursor and changes the server has not confirmed |
| `remote <url> [-token T]` | Sets the server |
| `sync` | Runs one scan, push and pull |
| `run [-v]` | Watches the folder and syncs continuously; logs to `.gosync/logs/` |
| `serve` | Runs the server replica |
| `gc` | Deletes objects and trees that nothing refers to |

## Architecture

**Hybrid replication.** Every device is a replica. The server is also a replica, but it never edits files. It just stays online, so devices that are rarely online at the same time can still exchange changes. Consistency is eventual: a device keeps accepting writes while offline and converges after it reconnects.

**Local tracking (git-like), in `.gosync/`:**

| Path | Contents |
|---|---|
| `objects/` | Content-addressed (SHA-256), immutable file blobs, written with temp file + atomic rename |
| `trees/` | Folder snapshots. Entries are sorted bytewise after NFC normalization, and each entry stores only `type hash name`. The root hash identifies the whole folder, so two devices are in sync when their root hashes match. |
| `state` | A bbolt database of per-path records: blob hash, version vector, tombstone flag, cached mtime/size, pending flag, and the last hash the server agreed on (the merge base). It also holds the pull cursor. bbolt's exclusive file lock means only one gosync instance can use a folder at a time. |
| `config` | Replica ID, device name, server URL, token |
| `HEAD` | Root tree of the current local state |
| `SYNCED` | Root tree the last time every change was confirmed by the server |

**Change detection.** mtime + size act as a cheap filter, and a file is rehashed only when they differ. Files whose mtime is within 2 s of the last scan ("racy") are always rehashed. Executable bits are not tracked, so root hashes match across Windows and Unix.

**Ordering.** Each file has a version vector (replica → counter). A replica bumps its own counter only when a local scan finds new content. Applying a remote update never bumps it. Deletes are tombstones that carry a vector.

**Protocol** (`internal/protocol`, `internal/cloud`): `POST /v1/push` sends changed records. The server compares vectors and answers `accepted`, `duplicate`, `stale` or `conflict` (along with its current version). `GET /v1/changes?since=N` returns the latest version of each path changed after sequence N. Blobs move separately (`/v1/blobs/missing`, `PUT/GET /v1/blobs/{hash}`), so content is uploaded only once. `GET /v1/events` is a server-sent event stream that tells agents to pull immediately. Agents also rescan periodically as a fallback. Sync logic is behind the `cloud.Store` / `cloud.BlobStore` interfaces. Two implementations exist: in-memory, used in tests, and bbolt + filesystem, used by `serve`. A DynamoDB + S3 implementation can be added later without changing the protocol.

**Conflicts.** These apply when two vectors are concurrent:

| Case | Result |
|---|---|
| Both sides deleted | Stays deleted |
| Edit vs delete | The edit wins |
| Same content on both sides | Vectors are merged; no conflict |
| Text files | Three-way line merge using the last synced version as the base. CRLF/LF is normalized before diffing. |
| Overlapping text edits, or binary files (PDF, DOCX…) | The server's version keeps the path. The local version is saved as `name (conflict <device> <time>).ext`, which then syncs like any other file. |

The resolved record gets the merged vector, which dominates both inputs, and is pushed again.

**Daemon behavior:**
- One goroutine owns state. fsnotify adds one watch per directory and debounces events for 500 ms. A full rescan runs every 5 minutes and at startup.
- The agent ignores its own writes, because the hash recorded in state already matches.
- Before overwriting a file, the agent re-checks it on disk, so an edit made since the last scan becomes a conflict instead of being lost.
- Failed syncs and event-stream reconnects retry with exponential backoff plus jitter.
- Shutdown on SIGINT/SIGTERM is graceful.
- Logs rotate through lumberjack.

**PDF reading positions** (`internal/hlc`, `internal/reading`, `internal/web`):
- The reader is PDF.js 6.5 (legacy build, so older WebKit works), embedded in the binary. It tracks the page, scroll position within the page, and total pages, and saves about a second after you stop scrolling. Saves also go out when the tab is hidden and are retried after the device has been offline.
- Each position carries a hybrid logical clock (HLC) timestamp and a `base`: the timestamp of the last server position this device saw. HLCs give a total order that respects causality even when device clocks are wrong. On receiving a remote position, the device's clock moves past it. Timestamps more than an hour in the future are rejected.
- An update is ordered when its `base` equals the stored position (or it comes from the same device). Ordered updates always apply: other open readers jump to the new page and show a toast, and a device opening the document starts there.
- Two devices that both moved without seeing each other's position are concurrent. `serve -position-policy` decides what happens:

| Policy | Concurrent updates |
|---|---|
| `prompt` (default) | The reader shows "On Laptop you reached page 25. Jump / Stay". Nothing moves by itself. |
| `lww` | The higher HLC wins |
| `furthest` | The higher page wins |

- The file list shows "p. 30 / 40 · iPhone · 2h ago" with a progress bar.

**Policy comparison** (`internal/readsim`, `gosync readsim`):
- The simulation replays the same random reading histories under each strategy, using the server's real decision code and real HLCs.
- In each history, one reader moves between devices with skewed clocks, sometimes reads offline, sometimes goes back to re-read, and sometimes switches devices within minutes.
- It reports:
  - how often an online device opens at the wrong page when the right page was knowable
  - how far off the page was
  - prompts per 100 sessions
  - how often the server lost the latest position
- Example: `gosync readsim -skew 0,10m,1h -offline 0.2 -back 0.1`.

**Filename hazards.** Paths are normalized to NFC with `/` separators. A file whose name Windows cannot store (`<>:"|?*`, reserved names, trailing dot/space), or whose name differs from another file only by case, is skipped with a warning. Editor and OS junk (`.DS_Store`, `._*`, `~$*`, `Thumbs.db`, `desktop.ini`, swap and partial-download files) is ignored.

## Layout

```
main.go, init.go, cmd_*.go   CLI (package main)
internal/vclock              version vectors
internal/pathnorm            NFC, ignore rules, cross-OS validation
internal/objstore            content-addressed blob store
internal/tree                Merkle trees, diff
internal/state               bbolt per-path records
internal/config, repo        .gosync layout, refs, GC
internal/scan                change detection
internal/merge               three-way text merge
internal/hlc                 hybrid logical clocks
internal/reading             reading positions and conflict policies
internal/web                 file list and PDF reader (embedded PDF.js)
internal/readsim             reading-position policy simulation
internal/protocol            wire types
internal/cloud               server replica: Store interface, service, HTTP
internal/client              HTTP client
internal/agent               push/pull/conflict resolution
internal/watch               recursive debounced fsnotify
internal/daemon              wiring, backoff
deploy/                      systemd, launchd, Task Scheduler
```

## Running as a service

- **CachyOS / Linux:** copy `deploy/gosync.service` to `~/.config/systemd/user/`, then run `systemctl --user enable --now gosync`.
- **macOS:** edit the paths in `deploy/com.gosync.agent.plist`, copy it to `~/Library/LaunchAgents/`, then run `launchctl load ~/Library/LaunchAgents/com.gosync.agent.plist`.
- **Windows:** run `powershell -File deploy\install-windows-task.ps1 -SyncFolder C:\Users\me\Sync`.

## Tests

```sh
go test -race ./...
```

`internal/agent/agent_test.go` runs several replicas against a real HTTP server. It covers:
- Add, edit and delete propagation
- Idempotent re-sync
- Three-way merge
- Binary conflict copies
- Edit-vs-delete
- An unscanned local edit racing a remote update
- Three replicas going offline and converging

Every scenario finishes by checking that all replicas have equal root hashes.

## Not yet implemented

- AWS backend (API Gateway, Lambda, DynamoDB, S3)
- Direct LAN sync
- Rename detection
- Server-side tombstone GC

## AI assistance

The code in this repository was written with Claude Code (Anthropic).
