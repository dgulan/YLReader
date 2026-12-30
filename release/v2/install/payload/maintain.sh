#!/usr/bin/env bash
# Maintenance for the installation created from this exact package/chain.
set -euo pipefail
usage(){ echo 'Usage: bash maintain.sh PROJECT PRIVATE_ENV {status|diagnose|stop-app|start-app|recreate-app|stop|start}' >&2; echo '       bash maintain.sh PROJECT PRIVATE_ENV uninstall --confirm-uninstall' >&2; exit 2; }
case ${3-} in
  status|diagnose|stop-app|start-app|recreate-app|stop|start) [[ $# == 3 ]] || usage ;;
  uninstall) [[ $# == 4 && ${4-} == --confirm-uninstall ]] || usage ;;
  *) usage ;;
esac
[[ ! -L $2 ]] || exit 2
private_env=$(realpath -e -- "$2")
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
sha256sum -c SHA256SUMS
source ./compose-chain.sh
chain_init "$1" "$private_env"
expected=$(IFS=,; echo "${labels[*]}")
cfg_dir=$(dirname -- "$private_env")
mutating=0
case $3 in
  stop-app|start-app|recreate-app|stop|start|uninstall) mutating=1 ;;
esac
if (( mutating )); then
  if declare -F acquire_project_lock >/dev/null; then
    acquire_project_lock
  fi
  if [[ -e "$cfg_dir/.upgrade-state.json" || -L "$cfg_dir/.upgrade-state.json" ]]; then
    echo 'Pending upgrade state exists; complete or roll back the upgrade before running maintenance changes' >&2
    exit 1
  fi
fi
app=$(c ps --all --quiet app)
partial_install=0
if [[ $app =~ ^[a-f0-9]{12,64}$ ]]; then
  installed=$(d container inspect --format '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$app")
  [[ $installed == "$expected" ]] || { echo 'Refusing to alter the installed Compose chain' >&2; exit 1; }
  hash=$(c config --hash app)
  active=$(d container inspect --format '{{index .Config.Labels "com.docker.compose.config-hash"}}' "$app")
  [[ $active =~ ^[a-f0-9]{64}$ && $hash == "app $active" ]] || { echo 'App config diverged; needs a separately validated migration' >&2; exit 1; }
elif (( !mutating )) && [[ -z $app ]]; then
  ids=$(d container ls -a --quiet --filter "label=com.docker.compose.project=$project")
  [[ -n $ids ]] || { echo 'Cannot uniquely identify existing App' >&2; exit 1; }
  while IFS= read -r id; do
    [[ -n $id ]] || continue
    [[ $id =~ ^[a-f0-9]{12,64}$ ]] || { echo 'Invalid project container identity' >&2; exit 1; }
    installed=$(d container inspect --format '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$id")
    [[ $installed == "$expected" ]] || { echo 'Refusing to inspect a mismatched Compose chain' >&2; exit 1; }
  done <<< "$ids"
  partial_install=1
else
  echo 'Cannot uniquely identify existing App' >&2; exit 1
fi
wait_healthy(){
  local id=$1 service=$2 deadline=$((SECONDS+90)) state
  while (( SECONDS<deadline )); do
    state=$(d container inspect --format '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$id")
    [[ $state == 'running healthy' ]] && return 0
    [[ $state == running\ * || $state == restarting\ * ]] || break
    sleep 1
  done
  echo "$service did not report healthy before the deadline" >&2
  return 1
}
existing_id(){
  local id
  id=$(c ps --all --quiet "$1") || return 1
  [[ $id =~ ^[a-f0-9]{12,64}$ ]] || { echo "Cannot uniquely identify existing $1" >&2; return 1; }
  printf '%s\n' "$id"
}
case $3 in
  status)
    if (( partial_install )); then echo 'Partial install detected (App container missing); showing read-only status.' >&2; fi
    c ps --all
    ;;
  diagnose)
    if (( partial_install )); then echo 'Partial install detected (App container missing); showing read-only diagnostics.' >&2; fi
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
    wait_healthy "$app" App
    ;;
  stop) c stop app worker1 worker2 valkey-cache valkey pg ;;
  start)
    pg=$(existing_id pg)
    valkey=$(existing_id valkey)
    valkey_cache=$(existing_id valkey-cache)
    worker1=$(existing_id worker1)
    worker2=$(existing_id worker2)
    d container start "$pg" >/dev/null
    wait_healthy "$pg" PG
    d container start "$valkey" >/dev/null
    wait_healthy "$valkey" Valkey
    d container start "$valkey_cache" >/dev/null
    wait_healthy "$valkey_cache" Valkey-Cache
    d container start "$worker1" "$worker2" >/dev/null
    d container start "$app" >/dev/null
    wait_healthy "$app" App
    ;;
  uninstall)
    c down
    printf '已保留具名数据卷：%s\n' "${project}_pg ${project}_cache ${project}_storage ${project}_cover_cache ${project}_ipc1 ${project}_ipc2"
    echo '宿主机私有配置与证书目录未删除。永久清空须另行备份、逐卷核对后手动 docker volume rm。'
    ;;
  recreate-app) c up -d --no-deps --force-recreate --no-build --pull never --wait --wait-timeout 90 app ;;
esac
