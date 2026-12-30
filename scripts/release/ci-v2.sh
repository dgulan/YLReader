#!/usr/bin/env bash
# Validation only. No registry login, Docker push, compose up, migrations, or database access setup.
set -euo pipefail
umask 077
[[ $EUID -ne 0 ]] || { echo 'Validation requires an unprivileged user.' >&2; exit 1; }
repo=$(cd -P -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$repo"
[[ $# == 1 ]] || { echo 'usage: ci-v2.sh api|go|frontend|compose|layout' >&2; exit 64; }
scratch=$(mktemp -d /tmp/ylrc.XXXXXX)
trap 'rm -rf -- "$scratch"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir -m 700 "$scratch"/{home,c,t}
[[ $(stat -c '%a:%u' "$scratch/c") == "700:$EUID" && $(readlink -f "$scratch/c") == "$scratch/c" ]]
modcache=$(env GOENV=off GOTOOLCHAIN=local go env GOMODCACHE 2>/dev/null || true)
gocache=$(env GOENV=off GOTOOLCHAIN=local go env GOCACHE 2>/dev/null || true)
# No inherited DB, Valkey, proxy, credentials, GOTMPDIR, go flags, or npm user configuration.
clean(){ env -i PATH="$PATH" HOME="$scratch/home" TMPDIR="$scratch/t" LANG=C.UTF-8 \
  GOMODCACHE="$modcache" GOCACHE="$gocache" GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  GOENV=off GOTELEMETRY=off "$@"; }
go_ready(){
  [[ -d "$modcache" && -n "$gocache" ]]
  [[ $(clean go version) == 'go version go1.27.5 linux/amd64' ]]
}
node_ready(){
  [[ $(clean node --version) == 'v22.23.5' && $(clean npm --version) == '10.9.9' ]]
}
case "$1" in
  api)
    go_ready; node_ready
    gen_go=$(command -v oapi-codegen)
    gen_ts="$repo/frontend/node_modules/.bin/openapi-typescript"
    clean "$gen_go" --version | grep -Eq '(^|[[:space:]])v2\.4\.1([[:space:]]|$)'
    clean "$gen_ts" --version | grep -Exq 'v?7\.13\.0'
    # The v2 Go artifact is types-only; handlers served by the product are not regenerated here.
    clean "$gen_go" -generate types -package browsercontract -o "$scratch/v2.go" docs/openapi-v2-candidate.yaml
    clean "$gen_ts" docs/openapi-v2-candidate.yaml -o "$scratch/schemaV2.d.ts"
    cmp "$scratch/v2.go" backend/internal/api/browsercontract/generated.gen.go
    cmp "$scratch/schemaV2.d.ts" frontend/src/api/schemaV2.d.ts
    python3 - docs/openapi-v2-candidate.yaml <<'OPENAPI409'
import re
import sys

exempt = {"POST /auth/login", "GET /auth/me", "GET /health", "GET /healthz", "GET /readyz"}
lines = open(sys.argv[1], encoding="utf-8").read().splitlines()
in_paths = False
cur_path = ""
cur_method = ""
in_resp = False
has_409 = False
missing = []

def flush():
    if cur_path and cur_method:
        key = f"{cur_method.upper()} {cur_path}"
        if key not in exempt and not has_409:
            missing.append(key)

for line in lines:
    if line == "paths:":
        in_paths = True
        continue
    if in_paths and re.match(r"^[a-z]+:", line):
        flush()
        break
    if not in_paths:
        continue
    pm = re.match(r"^  (/[^:]+):$", line)
    if pm:
        flush()
        cur_path, cur_method, in_resp, has_409 = pm.group(1), "", False, False
        continue
    mm = re.match(r"^    (get|post|put|patch|delete):$", line)
    if mm:
        flush()
        cur_method, in_resp, has_409 = mm.group(1), False, False
        continue
    if re.match(r"^      responses:$", line):
        in_resp = True
        continue
    if in_resp and re.match(r"^      [a-z]", line):
        in_resp = False
        continue
    if in_resp and re.match(r"^        ('?409'?|\"?409\"?|default):", line):
        has_409 = True

if missing:
    sys.exit("Protected OpenAPI operations missing 409 session conflict response: " + ", ".join(missing))
OPENAPI409
    printf 'v2 OpenAPI generated artifacts match byte for byte\n'
    ;;
  go)
    go_ready
    cd backend
    clean go test -json -mod=readonly -buildvcs=false -p 2 -count=1 ./cmd/backup ./internal/backup > "$scratch/v2-backup.jsonl" || {
        cat "$scratch/v2-backup.jsonl"; exit 1;
      }
    cat "$scratch/v2-backup.jsonl"
    python3 - "$scratch/v2-backup.jsonl" <<'V2BACKUP'
import json
import sys
want = {
    "yreader/backend/cmd/backup": {"TestBackupCLIRouting", "TestBackupCLIRejectsLegacyAndUnknown", "TestBatch1LibraryCheckCLI"},
    "yreader/backend/internal/backup": {"TestV2ArchiveAuthenticationAndInventory", "TestAppRestoreOnlineURL", "TestAppArchiveStreamEndAndIdentity", "TestYLB003EmptyChapterSeal", "TestYLB021HeaderKeyCategory", "TestYLB003AndHistoricalLibraryCheck", "TestRestoreHeaderAuthentication", "TestRestoreHeaderUnicodeEscapes", "TestV2StatementTimeoutFromContext"},
}
tops = {p: set() for p in want}
packages = set()
for line in open(sys.argv[1], encoding="utf-8"):
    item = json.loads(line)
    action, pkg, case = item.get("Action"), item.get("Package"), item.get("Test")
    if action in {"fail", "skip"}:
        sys.exit("Unexpected v2 backup outcome: " + str(pkg) + " " + str(case))
    if action != "pass":
        continue
    if pkg not in want:
        sys.exit("Unexpected v2 backup package: " + str(pkg))
    if case is None:
        packages.add(pkg)
    elif "/" not in case:
        tops[pkg].add(case)
if packages != set(want) or any(not tests <= tops[pkg] for pkg, tests in want.items()):
    sys.exit("Incomplete v2 backup test execution")
print("v2 backup core gate passed", sum(len(v) for v in tops.values()), "top-level tests")
V2BACKUP
    clean W65_CONTROL_ROOT="$scratch/c" go test -mod=readonly -buildvcs=false -p 2 -count=1 ./...
    clean W65_CONTROL_ROOT="$scratch/c" go test -mod=readonly -buildvcs=false -p 2 -count=1 -run '^$' ./...
    clean W65_CONTROL_ROOT="$scratch/c" go test -mod=readonly -buildvcs=false -p 2 -count=1 -tags integration -run '^$' ./...
    ;;
  frontend)
    node_ready
    cd frontend
    clean npm run type-check
    clean npm test
    clean npm run build
    ;;
  compose)
    export COMPOSE_DISABLE_ENV_FILE=1
    # A parser-only fixture. The marked strings are not credentials or a deployable .env.
    cat >"$scratch/compose.env" <<'FIXTURE'
YLREADER_APP_IMAGE=ylreader-ci/app:compose-model-only
YLREADER_WORKER_IMAGE=ylreader-ci/worker:compose-model-only
YLREADER_PG_IMAGE=postgres:16.16
YLREADER_VALKEY_IMAGE=valkey/valkey:8.1.13
YLREADER_PG_BOOTSTRAP_PASSWORD=NOT_A_CREDENTIAL
YLREADER_MIGRATOR_PASSWORD=NOT_A_CREDENTIAL
YLREADER_APP_PASSWORD=NOT_A_CREDENTIAL
YLREADER_VALKEY_PASSWORD=NOT_A_CREDENTIAL
YLREADER_HEADER_KEY=NOT_A_VALID_KEY
YLREADER_SEED_USER=invalid-model-fixture
YLREADER_SEED_PASSWORD=NOT_A_CREDENTIAL
YLREADER_V2_PG_IP=172.30.81.10
YLREADER_V2_VALKEY_IP=172.30.81.11
YLREADER_V2_VALKEY_CACHE_IP=172.30.81.12
YLREADER_V2_ORIGIN=https://127.0.0.1:8443
YLREADER_V2_HTTPS_PORT=8443
YLREADER_V2_TLS_DIR=/nonexistent-ylreader-ci-tls
YLREADER_V2_SUBNET=172.30.81.0/24
FIXTURE
    clean COMPOSE_DISABLE_ENV_FILE=1 docker compose --project-name ylreader-ci-model --env-file "$scratch/compose.env" -f compose.v2.yaml config --format json > "$scratch/compose.json"
    python3 - "$scratch/compose.json" <<'COMPOSE'
import json
import sys
def require(ok, message):
    if not ok:
        sys.exit(message)
with open(sys.argv[1], encoding="utf-8") as stream:
    model = json.load(stream)
services = model["services"]
require(set(services) == {"pg", "valkey", "valkey-cache", "permissions", "migrate", "app", "worker1", "worker2"}, "Unexpected v2 Compose services")
for name, service in services.items():
    require(service.get("pull_policy") == "never", f"Unexpected pull policy: {name}")
    if name.startswith("worker"):
        require(service.get("network_mode") == "none" and service.get("read_only") and service.get("user") == "10001:10001", f"Worker isolation changed: {name}")
        require(service.get("image") == "ylreader-ci/worker:compose-model-only", f"Worker image changed: {name}")
    if name != "app":
        require(not service.get("ports"), f"Unexpected published dependency: {name}")
require(services["app"].get("image") == "ylreader-ci/app:compose-model-only", "App image changed")
require(all(port.get("host_ip") == "127.0.0.1" for port in services["app"].get("ports", ())), "Unexpected App bind address")
print("Canonical v2 Compose model validated (no services started)")
COMPOSE
    ;;
  layout)
    for role in app worker; do
      file="scripts/release/Dockerfile.v2.$role"
      [[ $(grep -Ec '^FROM scratch$' "$file") == 1 && $(grep -c '^FROM ' "$file") == 1 ]]
      grep -Fxq 'USER 10001:10001' "$file"
    done
    [[ -r scripts/release/build-v2-offline.sh ]]
    sha256sum scripts/release/{build-v2-offline.sh,Dockerfile.v2.app,Dockerfile.v2.worker} \
      backend/go.{mod,sum} frontend/package-lock.json docs/openapi-v2-candidate.yaml
    printf 'Qualified publication target names (not pushed): %s and %s; platform linux/amd64 only\n' \
      ghcr.io/dgulan/ylreader ghcr.io/dgulan/ylreader-worker
    ;;
  *) echo 'unknown validation command' >&2; exit 64;;
esac

