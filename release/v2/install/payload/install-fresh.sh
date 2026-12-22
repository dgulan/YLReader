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
# Reject an existing or partly-installed project, including stopped resources.
for kind in container network volume; do
  args=(-q); if [[ $kind == container ]]; then args+=(-a); fi
  ids=$(d "$kind" ls "${args[@]}" --filter "label=com.docker.compose.project=$project") || exit 1
  [[ -z $ids ]] || { echo "Project already owns $kind resources; stopping without changes" >&2; exit 1; }
done
for name in private loopback_edge source_egress; do
  found=$(d network ls --format '{{.Name}}' --filter "name=${project}_$name")
  if grep -Fxq "${project}_$name" <<< "$found"; then echo 'Existing named network; stopping' >&2; exit 1; fi
done
for name in pg cache storage cover_cache ipc1 ipc2; do
  found=$(d volume ls --format '{{.Name}}' --filter "name=${project}_$name")
  if grep -Fxq "${project}_$name" <<< "$found"; then echo 'Existing named volume; stopping' >&2; exit 1; fi
done
python3 preflight.py --env-file "$cfg" --archive "$zip" --sha256 "$YLREADER_INSTALL_SHA256" --check-loaded --project-name "$project"
c up -d --no-build --pull never --wait --wait-timeout 90 pg
c up -d --no-deps --no-build --pull never migrate
c wait migrate
checked=$(c run --rm --no-deps -T migrate schema-v2 check)
pattern='^schema-v2 check: ok \(instance ([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\)$'
[[ $checked =~ $pattern ]] || { echo 'Unexpected database identity; App not started' >&2; exit 1; }
instance=${BASH_REMATCH[1]}
c run --rm --no-deps -T migrate schema-v2 username-acl-enable "--instance=$instance" --production-confirm-db=ylreader_v2
c up -d --no-build --pull never --wait --wait-timeout 90 valkey worker1 worker2
c up -d --no-deps --no-build --pull never --wait --wait-timeout 90 app
