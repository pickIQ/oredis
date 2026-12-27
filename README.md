<p align="center">
  <img src="assets/logo.png" width="420" alt="O'Redis">
</p>

<p align="center">
  <strong>An in-memory key-value store with TTL, served over HTTP.</strong><br>
  Written in plain Go — no frameworks, no third-party dependencies.
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.25+">
  <img src="https://img.shields.io/badge/dependencies-none-success" alt="No dependencies">
  <img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT License">
</p>

---

## About

O'Redis is a minimal Redis-flavoured key-value store exposed through a JSON HTTP API. Keys can be stored
indefinitely or with a time-to-live, after which they stop being visible to clients. The amount of data the
store will hold can be capped, so a misbehaving client cannot take the whole process down.

This is a **learning project**. It was built deliberately from the ground up — no router libraries, no logging
libraries, no DI containers — to understand how a Go web service actually works underneath the abstractions
most projects reach for by default. Everything here is the standard library.

It is not intended for production use. If you need a real key-value store, use [Redis](https://redis.io).

### Design notes

A few decisions worth calling out, since they are the point of the exercise:

- **Routing** uses `net/http.ServeMux` with the method-and-pattern syntax introduced in Go 1.22
  (`GET /keys/{key}`), which also gives correct `405 Method Not Allowed` handling for free.
- **Concurrency** follows the idiomatic Go model: one goroutine per request, shared state guarded by a
  `sync.RWMutex`. This differs from real Redis, which is single-threaded and gets atomicity for free.
- **TTL** is stored as an absolute expiry instant, not a duration. Expiry is both lazy and active: an expired
  key becomes invisible to clients immediately, and a background janitor goroutine reclaims its memory once a
  minute. The janitor stops when the server's `context` is cancelled.
- **Memory limit** uses approximate accounting: every entry costs `len(key) + len(value) + 64` bytes, where 64
  covers the map slot, string headers and the expiry timestamp. A running total is kept under the same mutex
  as the map, so checking the limit is O(1). When the limit is reached, writes are rejected rather than
  existing keys being evicted — the equivalent of Redis's `noeviction` policy.
- **Middleware** is plain `func(http.Handler) http.Handler` composition. No framework required.
- **Graceful shutdown**: on `SIGINT`/`SIGTERM` the server stops accepting connections and gives in-flight
  requests up to 5 seconds to finish.
- **Dependencies are injected explicitly** through constructors. `cmd/server` is the only place in the
  codebase that knows which `Store` implementation is in use.

---

## Quick start

```bash
git clone https://github.com/pickIQ/oredis.git
cd oredis
go run ./cmd/server
```

The server listens on `:8080` by default, with no memory limit and a 1 MiB request body limit.

```bash
# store a key that lives forever
curl -X PUT localhost:8080/keys/greeting \
  -H "Content-Type: application/json" \
  -d '{"value":"hello"}'

# read it back
curl localhost:8080/keys/greeting
# {"value":"hello"}

# store a key that expires in 30 seconds
curl -X PUT localhost:8080/keys/session \
  -H "Content-Type: application/json" \
  -d '{"value":"abc123","ttl_seconds":30}'

# list every live key
curl localhost:8080/keys
# {"greeting":"hello","session":"abc123"}

# delete a key
curl -X DELETE localhost:8080/keys/greeting
```

---

## API

| Method   | Path           | Request body                              | Success          | Errors              |
| -------- | -------------- | ----------------------------------------- | ---------------- | ------------------- |
| `GET`    | `/keys`        | — (query: `include_expired=true`)         | `200` + all keys | `400`               |
| `GET`    | `/keys/{key}`  | —                                         | `200` + value    | `404`               |
| `PUT`    | `/keys/{key}`  | `{"value": string, "ttl_seconds": int}`   | `204`            | `400`, `413`, `507` |
| `DELETE` | `/keys/{key}`  | —                                         | `204`            | `404`               |
| `GET`    | `/healthz`     | —                                         | `200`            | —                   |
| `GET`    | `/version`     | —                                         | `200`            | —                   |

> `/panic` is a debugging route that deliberately panics, to exercise the recovery middleware. It should not be
> exposed outside local development.

### Semantics

`PUT` is an **upsert** and is idempotent: it creates the key if absent and fully replaces it if present,
including its TTL. Sending the same request twice leaves the store in the same state.

`ttl_seconds` is optional. Omitting it, or sending `0`, stores the key **without expiry** — matching the
behaviour of `SET` without `EX` in Redis.

`GET` and `DELETE` agree on what "exists" means: an expired key is reported as missing by both, even though
it may still occupy memory until the janitor reclaims it.

`GET /keys` returns a JSON object of every live key and its value. With `include_expired=true` it also
includes expired keys that the janitor has not reclaimed yet. The parameter accepts anything
`strconv.ParseBool` does (`true`, `1`, `false`, `0`, …); any other value is a `400`.

### Limits

Two independent limits protect the process, both configurable (see [Configuration](#configuration)):

- **Request body size** (`-max-body-size`). A `PUT` whose body exceeds it is rejected with `413` before the
  value is fully read into memory. This matters because a limit inside the store alone could not stop a
  single huge request from allocating memory while it is being decoded.
- **Store memory** (`-max-memory`). When a write would push the store over the limit, expired keys are
  reclaimed first; if that still does not free enough room, the write is rejected with `507` and no live key
  is touched. Reads and deletes keep working, so clients can always free space.

A few consequences worth knowing:

- Overwriting a key is charged only the **difference** in size, so replacing a value with one of the same
  size or smaller always succeeds, even when the store is full.
- An entry larger than the entire memory limit gets `413`, not `507`: `507` means "no room right now, free
  some and retry", while `413` means "this will never fit, do not retry".
- Accounting is approximate. Because of garbage-collector headroom (the heap may grow up to 2× the live data
  under the default `GOGC=100`) and per-request buffers, set `-max-memory` to roughly 40–50% of the memory
  available to the process. Setting `GOMEMLIMIT` as well is a useful complement — but it only tells the
  garbage collector when to work harder; it does not cap the data.

### Response shapes

```jsonc
// 200 OK — GET /keys/{key}
{ "value": "hello" }

// 200 OK — GET /keys
{ "greeting": "hello", "session": "abc123" }

// any error
{ "error": "memory limit reached" }
```

`204 No Content` responses carry no body, as the status implies.

| Status | `error`                         | When                                                   |
| ------ | ------------------------------- | ------------------------------------------------------ |
| `400`  | `invalid input data`            | `PUT` body is not valid JSON                           |
| `400`  | `invalid include_expired value` | `GET /keys` with a non-boolean `include_expired`       |
| `404`  | `key not found`                 | `GET` of a missing or expired key                      |
| `404`  | `key not found or expired`      | `DELETE` of a missing or expired key                   |
| `413`  | `request body too large`        | `PUT` body exceeds `-max-body-size`                    |
| `413`  | `value too large`               | a single entry is larger than the whole `-max-memory`  |
| `507`  | `memory limit reached`          | the store is full, even after reclaiming expired keys  |
| `500`  | `something went wrong`          | unexpected error or a recovered panic                  |

---

## Configuration

Configuration is read from command-line flags, falling back to environment variables, then to defaults.
Invalid values fail fast at startup rather than being silently ignored.

| Flag             | Environment variable   | Default             | Description                                    |
| ---------------- | ---------------------- | ------------------- | ---------------------------------------------- |
| `-port`          | `OREDIS_PORT`          | `8080`              | HTTP listen port, `1`–`65535`                  |
| `-max-memory`    | `OREDIS_MAX_MEMORY`    | `0` (no limit)      | store memory limit in bytes, must be `>= 0`    |
| `-max-body-size` | `OREDIS_MAX_BODY_SIZE` | `1048576` (1 MiB)   | maximum request body in bytes, must be `> 0`   |

```bash
go run ./cmd/server -port=9090 -max-memory=104857600   # 100 MiB of data
OREDIS_PORT=9090 OREDIS_MAX_MEMORY=104857600 go run ./cmd/server
go run ./cmd/server -h                                  # list all flags with their defaults
```

On Windows PowerShell, set environment variables like this instead:

```powershell
$env:OREDIS_MAX_MEMORY = "104857600"; go run ./cmd/server
```

---

## Project layout

```
cmd/
  server/           entry point — wires dependencies together, nothing else
internal/
  config/           configuration loading and validation
  store/            the key-value store: interface, in-memory implementation, TTL, memory accounting
  httpapi/          HTTP handlers and route registration
  middleware/       recovery, request logging, request body size limit
  response/         JSON response helpers shared across layers
```

The dependency direction is strictly one-way: `httpapi` depends on the `store` *interface*, never on a
concrete implementation. `middleware` knows nothing about the application's domain at all.

---

## Development

```bash
go test ./...            # run the test suite
go test -race ./...      # run it with the race detector
go test -v ./...         # verbose, with subtest names
go vet ./...             # static analysis
gofmt -l .               # list files that need formatting
```

The test suite covers:

- **store** — unit tests, TTL behaviour, the janitor, and the memory limit: overwrites charged by size
  difference, expired keys reclaimed on demand, and concurrent writers that must never exceed the limit.
  Most memory tests also check the accounting invariant — that the running total always equals a fresh
  recount of every entry.
- **httpapi** — table-driven tests through `net/http/httptest`, exercising routing, decoding, status codes
  (including `413` and `507`), and store side effects.
- **middleware** — the request body limit, including the exact-limit boundary.
- **config** — parsing of integer environment variables.

> **Note:** `-race` requires cgo and a working C toolchain. On Windows this is easiest under WSL.

---

## Roadmap

Planned, in rough order:

- [x] Active TTL eviction — a background goroutine that reclaims expired keys, cancellable via `context`
- [x] Graceful shutdown on `SIGINT`/`SIGTERM`, draining in-flight requests
- [x] Memory limit with approximate accounting, plus a request body size limit
- [ ] `/stats` endpoint exposing memory usage and key count
- [ ] LRU eviction as an alternative to rejecting writes when the store is full
- [ ] Benchmarks and `pprof` profiling; sharded map to reduce mutex contention
- [ ] Snapshot persistence, so data survives a restart
- [ ] Container image and CI pipeline

---

## License

MIT. See [LICENSE](LICENSE).
