# Sourced only by package entry points. The .env is parsed as data, never executed.
chain_init(){
  project=$1
  [[ $project =~ ^[a-z0-9][a-z0-9_-]*$ ]] || { echo 'Invalid project name' >&2; return 2; }
  [[ ! -L $2 ]] || { echo 'Private configuration must not be a symlink' >&2; return 2; }
  cfg=$(realpath -e -- "$2") || return 2
  package=$(pwd -P)
  local plan f
  plan=$(python3 "$package/install_plan.py" "$cfg") || return 2
  files=(); labels=()
  while IFS= read -r f; do
    case $f in
      compose.yaml|compose.compat.yaml|compose.public.yaml|compose.source-egress.yaml|compose.source-egress-compat.yaml|compose.edge-compat.yaml) ;;
      *) echo 'Unexpected Compose plan' >&2; return 2;;
    esac
    files+=(-f "$package/$f")
    labels+=("$package/$f")
  done <<< "$plan"
}
docker_bin(){
  local candidate
  for candidate in /usr/bin/docker /usr/local/bin/docker /var/packages/ContainerManager/target/usr/bin/docker; do
    if [[ -x $candidate ]]; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done
  printf '%s\n' /usr/bin/docker
}
d(){ env -i PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin HOME="$HOME" COMPOSE_DISABLE_ENV_FILE=1 "$(docker_bin)" --host unix:///var/run/docker.sock "$@"; }
c(){ d compose --project-name "$project" --env-file "$cfg" "${files[@]}" "$@"; }

project_lock_dir(){
  local base="${YLREADER_LOCK_DIR:-}"
  if [[ -z $base ]]; then
    if [[ $EUID -eq 0 && -d /run && -w /run ]]; then
      base=/run/ylreader-v2-locks
    else
      base="${TMPDIR:-/tmp}/ylreader-v2-locks-${EUID}"
    fi
  fi
  mkdir -p -m 0700 "$base" || return 1
  [[ ! -L $base && -d $base && -O $base ]] || { echo 'Unsafe project lock directory' >&2; return 1; }
  printf '%s\n' "$base"
}

acquire_project_lock(){
  local dir lock_path
  dir=$(project_lock_dir) || exit 1
  lock_path="$dir/${project}.lock"
  [[ ! -L $lock_path ]] || { echo 'Project lock path must not be a symlink' >&2; exit 1; }
  ( umask 077; : >> "$lock_path" ) || exit 1
  [[ ! -L $lock_path && -f $lock_path && -O $lock_path ]] || { echo 'Unsafe project lock file' >&2; exit 1; }
  exec 9<>"$lock_path"
  flock -n 9 || { echo "Project $project already has an active install, upgrade, or maintenance operation" >&2; exit 1; }
}

# Shared fresh-only ownership gate; never deletes resources.
fresh_project_guard(){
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
}
