#!/usr/bin/env bash
# Only App maintenance for the installation created from this exact package/chain.
set -euo pipefail
if [[ $# != 3 ]]; then
  echo 'Usage: bash maintain.sh PROJECT PRIVATE_ENV {status|stop-app|start-app|recreate-app}' >&2; exit 2
fi
case $3 in status|stop-app|start-app|recreate-app) ;; *) exit 2;; esac
[[ ! -L $2 ]] || exit 2
private_env=$(realpath -e -- "$2")
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
sha256sum -c SHA256SUMS
source ./compose-chain.sh
chain_init "$1" "$private_env"
app=$(c ps --all --quiet app)
[[ $app =~ ^[a-f0-9]{12,64}$ ]] || { echo 'Cannot uniquely identify existing App' >&2; exit 1; }
installed=$(d container inspect --format '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$app")
expected=$(IFS=,; echo "${labels[*]}")
[[ $installed == "$expected" ]] || { echo 'Refusing to alter the installed Compose chain' >&2; exit 1; }
hash=$(c config --hash app)
active=$(d container inspect --format '{{index .Config.Labels "com.docker.compose.config-hash"}}' "$app")
[[ $active =~ ^[a-f0-9]{64}$ && $hash == "app $active" ]] || { echo 'App config diverged; needs a separately validated migration' >&2; exit 1; }
case $3 in
  status) c ps --all ;;
  stop-app) c stop app ;;
  start-app)
    d container start "$app" >/dev/null
    deadline=$((SECONDS+90))
    while (( SECONDS<deadline )); do
      state=$(d container inspect --format '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$app")
      [[ $state == 'running healthy' ]] && exit 0
      [[ $state == running\ * || $state == restarting\ * ]] || break
      sleep 1
    done
    echo 'App did not report healthy before the deadline' >&2; exit 1
    ;;
  recreate-app) c up -d --no-deps --force-recreate --no-build --pull never --wait --wait-timeout 90 app ;;
esac
