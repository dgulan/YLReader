#!/usr/bin/env bash
# Only for fresh installations. Never run this against an existing project.
set -euo pipefail
if [[ $# != 3 ]]; then
  echo 'Usage: bash install-fresh.sh PROJECT PRIVATE_ENV INSTALL_ZIP (modes in private .env)' >&2; exit 2
fi
[[ ! -L $2 ]] || { echo 'Private configuration must not be a symlink' >&2; exit 2; }
private_env=$(realpath -e -- "$2")
zip=$(realpath -e -- "$3")
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
sha256sum -c SHA256SUMS
: "${YLREADER_INSTALL_SHA256:?Set the independently verified install ZIP SHA256}"
source ./compose-chain.sh
chain_init "$1" "$private_env"
acquire_project_lock
fresh_project_guard
python3 preflight.py --env-file "$cfg" --archive "$zip" --sha256 "$YLREADER_INSTALL_SHA256" --check-loaded --project-name "$project"
c up -d --no-build --pull never --wait --wait-timeout 90 pg
c up -d --no-deps --no-build --pull never migrate
c wait migrate
checked=$(c run --rm --no-deps -T migrate schema-v2 check)
pattern='^schema-v2 check: ok \(instance ([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\)$'
[[ $checked =~ $pattern ]] || { echo 'Unexpected database identity; App not started' >&2; exit 1; }
instance=${BASH_REMATCH[1]}
c run --rm --no-deps -T migrate schema-v2 username-acl-enable "--instance=$instance" --production-confirm-db=ylreader_v2
c up -d --no-build --pull never --wait --wait-timeout 90 valkey valkey-cache worker1 worker2
c up -d --no-deps --no-build --pull never --wait --wait-timeout 90 app
