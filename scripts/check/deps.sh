#!/usr/bin/env bash
# ADR-0002 is a promise about the dependency list: no third-party libraries
# except the infrastructure Anubis cannot reasonably write itself, and no
# third-party cryptography at all. Nothing enforced it, so the promise was
# only as good as whoever last read the ADR.
#
# It also checks go.mod is tidy. That is not housekeeping: an untidy file
# misreports what the project actually depends on. The MySQL driver sat marked
# `// indirect` while being a direct import of cmd/anubisd/syncengines, which
# is how a dependency ends up in the tree without anyone weighing it.
set -euo pipefail
cd "$(dirname "$0")/../.."

# Every third-party module the tree may require directly, and why it earns it.
#   connectrpc.com/connect      transport (RPC over HTTP, gRPC-compatible)
#   github.com/go-kit/kit       endpoint/middleware plumbing
#   github.com/gsoultan/storm/v2  query codegen used by the authz hot path
#   github.com/gsoultan/caduceus  every database driver: Postgres (the storage
#                               engine) and the database/sql drivers a sync
#                               SOURCE reads through (ADR: any engine)
#   google.golang.org/protobuf  generated-code runtime
#   golang.org/x/crypto         bcrypt ONLY, verify-only, from the one package
#                               internal/platform/crypto/legacyhash — imported
#                               password hashes from the system being replaced
#                               (ADR-0002 amendment, 2026-10-26)
ALLOWED='connectrpc.com/connect
github.com/go-kit/kit
github.com/gsoultan/storm/v2
github.com/gsoultan/caduceus
google.golang.org/protobuf
golang.org/x/crypto'

fail=0

for mod in . pkg/anubis; do
  # Direct requirements only: indirect ones are the allowed modules' own
  # business, and judging those is what `go mod tidy` and govulncheck are for.
  direct="$(cd "$mod" && awk '/^require \(/,/^\)/' go.mod \
    | grep -v '// indirect' \
    | awk '{print $1}' \
    | grep -E '^[a-z]' \
    | grep -vx 'require' \
    | grep -v '^github.com/gsoultan/anubis' || true)"

  while IFS= read -r dep; do
    [ -z "$dep" ] && continue
    if ! printf '%s\n' "$ALLOWED" | grep -qxF "$dep"; then
      echo "FAIL: $mod/go.mod requires $dep, which ADR-0002 does not allow." >&2
      echo "      Add it to scripts/check/deps.sh only with a reason in the ADR." >&2
      fail=1
    fi
  done <<< "$direct"
done

# Crypto is stdlib, without exception. golang.org/x/crypto is the one people
# reach for by reflex, so name it rather than waiting for the allowlist to
# catch it after somebody has already built on it.
# Anubis's own paseto and kdf packages are the stdlib implementations this
# rule exists to require, so they are not what it is looking for.
#
# One exemption, by path: internal/platform/crypto/legacyhash verifies bcrypt
# hashes imported from the system being replaced, and bcrypt is Blowfish,
# which the standard library does not have. Verify only, one package, named
# here so a second importer of x/crypto anywhere else still fails.
crypto_hits="$(grep -rn --include='*.go' -E '"(golang\.org/x/crypto|github\.com/[^"]*/(bcrypt|scrypt|argon2|jwt|jose|paseto))' \
  cmd internal pkg 2>/dev/null \
  | grep -v '"github.com/gsoultan/anubis/' \
  | grep -v '^internal/platform/crypto/legacyhash/' || true)"
if [ -n "$crypto_hits" ]; then
  echo "FAIL: third-party cryptography imported (ADR-0002: stdlib only):" >&2
  echo "$crypto_hits" >&2
  fail=1
fi

# caduceus is the only database driver (ADR-0002 amendment 2026-12-07). The
# allowlist above judges direct requirements; a driver can also arrive
# indirectly, through a module that brings its own, so the whole build graph
# is checked against the drivers Go programs usually reach for.
for mod in . pkg/anubis; do
  drivers="$(cd "$mod" && go list -m all 2>/dev/null | awk '{print $1}' | grep -E \
    '^(github\.com/jackc/pgx|github\.com/lib/pq|github\.com/go-sql-driver/|github\.com/mattn/go-sqlite3|modernc\.org/sqlite|github\.com/(denisenkom|microsoft)/go-mssqldb|github\.com/sijms/go-ora|github\.com/ClickHouse/clickhouse-go|go\.mongodb\.org/mongo-driver|github\.com/redis/go-redis|github\.com/go-redis/redis|github\.com/gocql/gocql)' || true)"
  if [ -n "$drivers" ]; then
    echo "FAIL: $mod builds with a database driver other than caduceus:" >&2
    echo "$drivers" >&2
    fail=1
  fi
done

# An untidy go.mod misreports the dependency list this script just checked.
for mod in . pkg/anubis; do
  if ! (cd "$mod" && go mod tidy -diff >/dev/null 2>&1); then
    echo "FAIL: $mod/go.mod is not tidy — run 'go mod tidy' and commit." >&2
    (cd "$mod" && go mod tidy -diff 2>&1 | head -20) >&2
    fail=1
  fi
done

[ "$fail" -eq 0 ] || exit 1
echo "ok: dependencies are on the ADR-0002 allowlist, caduceus is the only database driver, crypto is stdlib, go.mod is tidy"
