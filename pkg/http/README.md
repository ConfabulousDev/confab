# pkg/http

HTTP client with zstd compression, proxy support, retry logic, and typed errors.

## Files

| File | Role |
|------|------|
| `client.go` | `Client` struct, `newRequest` (shared URL + auth/User-Agent headers), `doJSON`, compression, retries, error handling |

## Key API

```go
client := http.NewClient(cfg, timeout)
err := client.Post("/api/v1/sync/chunk", reqBody, &respBody)
```

- **`NewClient(cfg, timeout)`** — Creates client with zstd encoder and timeout, on `net/http`'s shared `DefaultTransport`. Callers pass `DefaultTimeout` (30s) for API calls (`confab login` key validation uses 5s).
- **`Get` / `Post` / `Patch`** — JSON calls through the unexported `doJSON`: marshals JSON, optionally compresses, sends the request, handles retries/errors, unmarshals the response.
- **`GetRawToWriter(path, w)`** — Streaming GET that writes the raw response body to `w`. Used by `confab session download` for large transcript files. Body is streamed (never buffered) and capped at `maxStreamSize` (1GiB): a body over the cap is an error, never a silent truncation (kata wvn0). On any error the destination may be left partially populated, so callers should treat the output as incomplete on error.
- **`SetUserAgent(ua)`** — Package-level function, must be called once at startup (from `main.go`).
- **`BuildUserAgent(version)`** — Constructs the canonical user-agent string from a version.

## Sentinel Errors

| Error | HTTP Status | Meaning |
|-------|-------------|---------|
| `ErrUnauthorized` | 401, 403 | Invalid or expired API key |
| `ErrSessionNotFound` | 404 | Session doesn't exist on backend |
| `ErrConflict` | 409 | Duplicate resource |

Note: 429 (rate limited) errors use an internal sentinel (`errRateLimited`) since no callers currently need to distinguish rate limiting from other failures.

Callers use `errors.Is(err, http.ErrUnauthorized)` to handle specific cases.

## Design Decisions

**Zstd over gzip.** Better compression ratio for JSON payloads, which matters for large transcript chunks. The 1KB compression threshold (`compressionThreshold`) avoids compressing tiny payloads where overhead exceeds savings.

**Retry only on 429.** Rate limiting is transient and retryable. Other errors (400, 500) are not retried — they indicate bugs or server issues that won't resolve by waiting. Retries use exponential backoff (1s initial, 2x multiplier, 60s max) and respect integer `Retry-After` headers of 1..`maxRetryAfterSeconds` (3600s); larger or unparseable values fall back to the backoff.

**Bounded response reading.** Response bodies are read with `io.LimitReader` capped at `maxResponseSize` (32MB) to prevent memory exhaustion from malicious or malformed responses. `GetRawToWriter` streams instead of buffering, so it uses the larger `maxStreamSize` (1GiB) and errors, rather than truncating, past it. Error messages include response body truncated to 256 bytes via `truncateBody()` to avoid log flooding.

**Shared `http.DefaultTransport`.** `NewClient` leaves `Transport` nil, so every `Client` uses `net/http`'s `DefaultTransport` (kata avac). That gives backend calls (sync, list, retro, download, commit/PR linking, `confab login` key validation) the same behaviour as the rest of the CLI:
- `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY` are honoured. A user whose proxy can't reach the backend sets `NO_PROXY=<backend host>` to go direct. Loopback hosts are never proxied.
- Dial (30s) and TLS-handshake (10s) timeouts, idle-connection limits, and HTTP/2.
- One connection pool per process, so the daemon's Client rebuild after each auth failure doesn't strand idle connections.

The TLS 1.2 floor comes from Go's client default: with `MinVersion` unset, `crypto/tls` refuses anything older, and the GODEBUG that could revert this is removed in the go.mod toolchain (1.27). Plain `http://` backend URLs are allowed (local development).

**Never log payloads.** `doJSON` logs payload byte counts but never the content. Payloads contain transcript data which may include sensitive information even after redaction.

## How to Extend

**Adding a new error type:** Define a sentinel error (`var ErrFoo = errors.New("...")`), add a case in `mapStatusToError`, and document it above.

**Changing retry behavior:** Modify `maxRetries`, `initialBackoff`, `maxBackoff`, or `backoffMultiplier` constants. Consider that retry changes affect all API calls.

## Invariants

- `SetUserAgent()` must be called once at startup before any HTTP requests.
- `NewClient` must leave `Transport` nil: a hand-built `http.Transport` silently drops proxy support, timeouts and HTTP/2. Guarded by `TestNewClient_UsesDefaultTransportForEveryBackend`.
- Payloads must never be logged (privacy).
- Retry logic must only apply to 429 responses.
- Response bodies must always be read with a size limit (`maxResponseSize`, or `maxStreamSize` for streams) — never use unbounded `io.ReadAll` on HTTP responses. Hitting a limit must surface as an error where the caller would otherwise accept truncated data.
- `Retry-After` values above `maxRetryAfterSeconds` must be ignored — a malicious server must not be able to make the client sleep indefinitely.

## Testing

```bash
go test ./pkg/http/...
```

Tests use `httptest.NewServer` to verify compression thresholds, error handling, and retry behavior.

## Dependencies

**Uses:** `github.com/klauspost/compress/zstd`, `pkg/config` (UploadConfig for backend URL/API key), `pkg/logger`

**Used by:** `pkg/sync/` (via `Client`), `pkg/daemon/` (`ErrUnauthorized`/`ErrSessionNotFound` handling), `cmd/` (login, status validation), root `main.go` (`SetUserAgent`)
