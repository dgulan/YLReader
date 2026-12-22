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
