# Session Bookmarking

Saved debug sessions can be bookmarked with a human-readable name:

```bash
glassbox session save --name payroll-bug
glassbox session list
glassbox session load payroll-bug
```

`session load` is an alias for `session resume`. Lookups accept exact session
IDs, bookmark names, unique ID prefixes, and transaction hashes.

Bookmark names are stored with the saved session snapshot metadata and must be
unique.

## Persisted Session State

Each saved session captures the following context for reliable resumption:

### Build Artifact Discovery

When a local WASM binary is provided via `--wasm`, Glassbox records the file
path and its SHA-256 hash at save time. On resume, the integrity check will
warn you if the binary no longer exists or has been replaced.

```bash
glassbox debug --wasm ./target/wasm32-unknown-unknown/release/contract.wasm <tx-hash>
glassbox session save
```

### Protocol Conflict Resolution

If a `glassbox://` handler conflict was active when the session was saved, the
resume output will show a warning with the conflicting handler path and
remediation steps:

```bash
glassbox protocol:diagnose   # inspect current registration state
glassbox protocol:repair     # overwrite the conflicting registration
```

### Health & Readiness

The RPC health status is recorded at session-save time. On resume, a warning
is displayed if the endpoint was not fully healthy, prompting you to re-check:

```bash
glassbox doctor              # check current RPC and environment health
```

### Source Discovery & Fallback

The resolved contract source directory and any `--source-alias` mappings are
persisted so the session can be replayed identically:

```bash
glassbox debug --contract-source ./contracts/my_contract/src \
               --source-alias aliases.json <tx-hash>
glassbox session save
```

On resume, the source directory is re-validated. If it has moved or been
deleted, an actionable error is shown with guidance to re-run the debug command
with the correct `--contract-source` path.

