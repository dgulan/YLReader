#!/usr/bin/env bash
# Only App maintenance for the installation created from this exact package/chain.
set -euo pipefail
usage(){ echo 'Usage: bash maintain.sh PROJECT PRIVATE_ENV {status|diagnose|stop-app|start-app|recreate-app}' >&2; exit 2; }
if [[ $# != 3 ]]; then usage; fi
case $3 in status|diagnose|stop-app|start-app|recreate-app) ;; *) usage;; esac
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
  diagnose)
    printf 'Chain: %s\n' "$expected"
    # Project service status only; omit command lines and environment values.
    c ps --all --format 'table {{.Service}}\t{{.State}}\t{{.Health}}\t{{.ExitCode}}'
    ids=$(d container ls -a --quiet --filter "label=com.docker.compose.project=$project")
    while IFS= read -r id; do
      [[ -n $id ]] || continue
      [[ $id =~ ^[a-f0-9]{12,64}$ ]] || { echo 'Invalid project container identity' >&2; exit 1; }
      d container inspect --format 'Service={{index .Config.Labels "com.docker.compose.service"}} Status={{.State.Status}} Health={{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}} RestartCount={{.RestartCount}} OOMKilled={{.State.OOMKilled}} ExitCode={{.State.ExitCode}}' "$id"
    done <<< "$ids"
    printf 'Volumes:\n'
    d volume ls --format '{{.Name}}' --filter "label=com.docker.compose.project=$project"
    ;;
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
