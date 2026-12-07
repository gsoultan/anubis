# ADR-0002 — Where the no-third-party-library line falls

**Status:** accepted · **Date:** 2026-08-22

## Context

The project requires no third-party libraries. Taken literally in Go this is
impossible — you cannot speak the Postgres wire protocol without a driver. Taken
loosely it is meaningless. The boundary must be explicit, or it gets re-argued in
every merge request.

## Decision

Three tiers, each with a different rule.

| Tier | Examples | Rule |
| :--- | :--- | :--- |
| **Cryptographic primitives** | SHA-256, HMAC, AES-GCM, Ed25519, HKDF | **Never hand-roll.** Standard library only. |
| **Protocol and format layers** | PASETO, PAE, TOTP, session handling, migration runner | **Hand-write.** Small, and understanding them is the point. |
| **Infrastructure drivers** | Postgres wire protocol, Redis, gRPC/protobuf | **Accepted exceptions.** Zero security benefit to reimplementing. |

Writing your own AES is the one decision that will actually cause a breach.
Writing your own PASETO signer over `crypto/ed25519` is ~150 lines and entirely
reasonable.

## What Go 1.26 provides

| Need | Source | Third-party? |
| :--- | :--- | :--- |
| Ed25519 sign/verify | `crypto/ed25519` | No |
| AEAD | `crypto/aes` + `crypto/cipher` (GCM) | No |
| Key derivation | `crypto/hkdf` *(stdlib since 1.24)* | No |
| Password hashing | `crypto/pbkdf2` *(stdlib since 1.24)* | No |
| Hashing | `crypto/sha256`, `crypto/sha3` | No |
| CSPRNG | `crypto/rand` | No |
| Constant-time compare | `crypto/subtle` | No |
| HTTP routing, methods + patterns | `net/http.ServeMux` *(since 1.22)* | No |
| Structured logging | `log/slog` *(since 1.21)* | No |
| Templating | `html/template` | No |
| Embedded migrations | `embed` | No |

**Result: zero third-party cryptography.**

That claim went unenforced for a long time, which made it a description of
the dependency list on the day someone last read it. `scripts/check/deps.sh`
now runs in every pipeline and fails on three things: a direct requirement
outside the allowlist below, an import of third-party cryptography, and an
untidy `go.mod` — because a file that marks a direct import `// indirect`
misreports the very list this policy is about. (It did: the MySQL driver sat
`// indirect` while `cmd/anubisd/syncengines` imported it.)

The allowlist, and what each earns:

| Module | Tier | Why |
| :--- | :--- | :--- |
| `connectrpc.com/connect` | transport | RPC over HTTP, gRPC-compatible |
| `github.com/go-kit/kit` | plumbing | endpoint and middleware composition |
| `github.com/gsoultan/caduceus` | driver | every database driver: the Postgres wire protocol (the storage engine), and the `database/sql` drivers a sync **source** reads through (scope can be read from any engine) |
| `github.com/gsoultan/storm/v2` | codegen | query generation on the authz hot path |
| `google.golang.org/protobuf` | runtime | generated code needs its runtime |

None is on a security-critical path. Adding a seventh means editing the
allowlist, which means arriving here first — that is the whole mechanism.

## The one real gap: password hashing

Argon2id is the better KDF — memory-hard, GPU-resistant — and is **not** in the
standard library.

| Option | Assessment |
| :--- | :--- |
| `golang.org/x/crypto/argon2` | Best hash quality. Maintained by the Go team, but formally third-party. |
| **`crypto/pbkdf2` at ≥600k iterations** | **Chosen.** Standard library, OWASP-acceptable, zero dependencies. |
| Hand-write Argon2id from the RFC | **No.** Memory-hard function bugs are silent. |

**Design for the migration now.** Store algorithm and parameters *inside* the
hash string:

```
$pbkdf2-sha256$i=600000$<base64 salt>$<base64 hash>
```

Upgrading to Argon2id later is then a rehash on next successful login, with no
schema change. Reserve the format; the cost today is one decision.

## Rules that follow

1. **Ban `math/rand` repository-wide.** Lint it. This mistake has shipped in real
   auth systems.
2. **`internal/domain` imports nothing outside the standard library.** Enforced
   in CI.
3. **Every secret comparison uses `crypto/subtle` or `hmac.Equal`.** Never `==`.
4. **New dependencies require an ADR.** The list is short by design; keep it that
   way deliberately, not by accident.

## Consequences

**Positive** — a genuinely defensible dependency posture for a security service;
tiny supply-chain surface; the team understands its own cryptography.

**Negative** — more code to write and test; PBKDF2 is a weaker KDF than Argon2id;
some wheels reinvented.

**Accepted** — the reinvented wheels are format layers, where bugs are
discoverable by testing. The primitives, where bugs are silent, are not
reinvented.

## Amendment 2026-10-26 — one bcrypt exception, for imported passwords

The people moving onto Anubis from the system it replaces already have
passwords, stored as bcrypt. Asking every one of them to choose a new password
on cut-over day is the migration that gets postponed; keeping the hash and
verifying it once is the one that happens. bcrypt is Blowfish, which the
standard library does not have, and the tier-one rule above says never to
hand-roll a primitive — which rules out writing it.

So the allowlist gains a seventh module, under the narrowest terms that work:

| Module | Tier | Why |
| :--- | :--- | :--- |
| `golang.org/x/crypto` | primitive | **bcrypt verification only**, from the one package `internal/platform/crypto/legacyhash` |

What bounds it:

- **Verify only.** Nothing in the tree can *make* a bcrypt hash. The package
  exposes `IsLegacy`, `Describe` and `Verify`, and that is all.
- **One package.** `scripts/check/deps.sh` exempts that path by name and still
  fails any other import of `golang.org/x/crypto`.
- **Rehash on first use, always.** `kdf.Verify` reports a legacy hash as
  `needsRehash` unconditionally; the sign-in path replaces it with PBKDF2 at
  the installation's cost while the plaintext is in hand.
- **An expiry, always.** `ImportPasswordHash` refuses a legacy hash without
  one, and caps it at 90 days — the same fuse a platform key gets. A hash at
  the source's cost with no end date is a weak hash forever.

When the last imported hash has either been replaced or expired, the package
and the exemption can go, and this amendment with them.

## Amendment 2026-12-07 — caduceus is the only database driver

Anubis talked to its databases through three drivers from three vendors:
`github.com/jackc/pgx/v5` for its own Postgres, pgx's `database/sql` driver
for a Postgres sync source, and `github.com/go-sql-driver/mysql` for a MySQL
or MariaDB one. storm v2 moved its Postgres adapter onto caduceus, which
speaks the Postgres and MySQL protocols itself, with the standard library
only, and ships a `database/sql` driver for each.

So both vendor drivers leave the allowlist, and `github.com/gsoultan/caduceus`
takes their place:

| Was | Now |
| :--- | :--- |
| `pgxpool.Pool`, `pgx.Tx`, `pgx.Conn` | `caduceus.Pool`, `caduceus.Tx`, `caduceus.Conn`, opened by `database.NewPool` and `database.Connect` with the result formats storm's scanners read |
| storm's `pgxdrv` adapters | `caduceusdrv.Tx` and `caduceusdrv.Conn`; the pool goes through `database.poolExecutor`, one borrowed connection per statement |
| `database/sql` driver `pgx` | `caduceus` (`github.com/gsoultan/caduceus/stdlib`) |
| `database/sql` driver `mysql` | `caduceus-mysql` (`github.com/gsoultan/caduceus/mysql/stdlib`), which reads the same `user:pass@tcp(host)/db` DSN |

`scripts/check/deps.sh` now also fails when the module graph, indirect
requirements included, holds any of the database drivers Go programs usually
reach for. A driver that arrives through some other module's requirements is
still a driver.
