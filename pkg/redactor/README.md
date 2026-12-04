# pkg/redactor

JSON-aware sensitive data redaction engine. Applies regex patterns to transcript content before upload, preserving JSON structure.

## Files

| File | Role |
|------|------|
| `redactor.go` | Core redaction engine: `Redactor`, `Redact`, `RedactJSONLine`, JSON walking |

## Two Pattern Modes

### Value-based patterns
A regex applied to all JSON string values. Used for secrets with distinctive formats (e.g., `sk-ant-api03-...`). No `FieldPattern` set.

### Field-based patterns
A regex on field **names** (e.g., `password|secret|api_key`). When a field name matches, the field's **value** is redacted. Optionally combined with a value `Pattern` for more precise matching.

## Key API

```go
r, err := redactor.NewFromConfig(redactionConfig) // (*Redactor, error); nil when no patterns
redacted := r.RedactJSONLine(line)                // JSON-aware, one JSONL line
redacted := r.Redact(plainText)                   // text-only fallback
```

- **`NewFromConfig(cfg) (*Redactor, error)`** — Creates redactor from config; errors if a pattern regex doesn't compile. Includes default patterns if `use_default_patterns` is true or unset. Returns `nil` if no patterns (callers must nil-check).
- **`RedactJSONLine(line)`** — Redacts one JSONL line (without its line ending): parses it as JSON, recursively walks the structure, redacts string values, re-serializes. Falls back to text-mode `Redact()` for a line that isn't valid JSON. Callers split the lines: `pkg/sync`'s `FileTracker.ReadChunk` per chunk line, and `cmd/redaction.go` (`confab redaction-test`) streaming a file with no line cap.
- **`Redact(input)`** — Plain text redaction. Only applies value-based patterns (field-based patterns need JSON context).

## How to Extend

**Adding a new built-in redaction pattern:** Add to `GetDefaultRedactionPatterns()` in `pkg/config/upload.go` (not here). Patterns are part of the config system; this package is the engine. Order matters — more specific patterns should come before general ones to avoid partial matches.

**Adding a new pattern type:** Add a field to `config.RedactionPattern` in `pkg/config/upload.go` (the redactor compiles that type directly; there is no redactor-side copy), handle it in `compilePatterns()` and `redactStringValue()`. Consider whether the existing value/field modes are truly insufficient.

## Invariants

- **JSON structure must never be corrupted by redaction.** The parse-walk-redact-serialize pipeline ensures this. Never apply regex replacement directly to raw JSON strings.
- **The engine is JSON-shape- and provider-agnostic.** `RedactJSONLine` walks any JSON value tree; Claude transcripts, Claude agent JSONL, Codex rollouts, and OpenCode materialized JSONL all flow through the same pattern set. The backend's per-provider Redactions analytics cards depend on this CLI-side guarantee.
- **Redaction markers use `[REDACTED:TYPE]` format.** The `TYPE` comes from the pattern's `Type` field. Must be consistent — the backend may parse these markers.
- **Field-based patterns only work in JSON context.** They're skipped in plain text `Redact()` because there's no field name to match against.
- **No line-length limit here.** The engine takes one line as a string; any cap belongs to the caller that reads lines (the sync tracker sizes its line buffer from `types.MaxJSONLLineSize`).
- **Capture group redaction uses submatch byte indices**, not string replacement, to avoid replacing repeated text elsewhere in the match.

## Design Decisions

**JSON-aware redaction.** Naive regex replacement on raw JSON can break structure — e.g., replacing a value containing a quote character corrupts the JSON. The parse-walk-serialize approach is more work but guarantees valid output.

**Patterns defined in config, not redactor.** Default patterns live in `pkg/config/upload.go` because they're part of the user-facing configuration system. The redactor is a pure engine that takes compiled patterns as input. This separation allows custom patterns to be added via config without modifying the engine.

**`NewFromConfig` returns nil for a nil config or no patterns.** Callers that receive nil skip redaction entirely. It does not check `Enabled`; callers do (the `pkg/sync` engine), and `confab redaction-test` deliberately builds one even when redaction is disabled.

## Testing

```bash
go test ./pkg/redactor/...
```

- `redactor_test.go` — Core engine: JSON walking, value/field patterns, capture groups, edge cases
- `patterns_test.go` — Verifies default patterns match 20+ secret formats (API keys, tokens, credentials)
- `config_test.go` — Pattern compilation, `use_default_patterns` flag, config round-trip

## Dependencies

**Uses:** `pkg/config` (redaction config types, default patterns)

**Used by:** `pkg/sync/` (via `FileTracker.ReadChunk`), `cmd/` (redaction-test command)
