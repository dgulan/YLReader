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
      compose.yaml|compose.public.yaml|compose.source-egress.yaml) ;;
      *) echo 'Unexpected Compose plan' >&2; return 2;;
    esac
    files+=(-f "$package/$f")
    labels+=("$package/$f")
  done <<< "$plan"
}
d(){ env -i PATH=/usr/bin:/bin HOME="$HOME" COMPOSE_DISABLE_ENV_FILE=1 /usr/bin/docker --host unix:///var/run/docker.sock "$@"; }
c(){ d compose --project-name "$project" --env-file "$cfg" "${files[@]}" "$@"; }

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
