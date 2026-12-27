#!/usr/bin/env bash
# Local artifact builder. No registry, no downloads, no push, no production mounts.
set -euo pipefail
umask 077
test "$(id -u)" = 1000
ROOT=$(git rev-parse --show-toplevel); cd "$ROOT"
rev=$(git rev-parse HEAD); tree=$(git rev-parse 'HEAD^{tree}')
test -z "$(git status --porcelain)"
: "${E01_OUTPUT:?absolute new artifact directory required}"
: "${E01_GO_ROOT:?approved local Go tree required}"
: "${E01_NODE_ROOT:?approved local Node tree required}"
: "${E01_GO_CACHE:?approved local Go module cache required}"
: "${E01_NPM_CACHE:?approved local npm cache required}"
: "${E01_HELPER_ID:?qualified immutable helper image ID required}"
: "${E01_CA_PARENT_ID:?sealed immutable CA parent image ID required}"
for p in "$E01_GO_ROOT" "$E01_NODE_ROOT" "$E01_GO_CACHE" "$E01_NPM_CACHE"; do case "$p" in /*) test -d "$p";; *) exit 64;; esac; done
case "$E01_OUTPUT" in /*) test ! -e "$E01_OUTPUT";; *) exit 64;; esac
for image in "$E01_HELPER_ID" "$E01_CA_PARENT_ID"; do
 [[ "$image" =~ ^sha256:[a-f0-9]{64}$ ]]
 test "$(docker image inspect -f '{{.Id}} {{.Os}}/{{.Architecture}}' "$image")" = "$image linux/amd64"
done
mkdir -m700 "$E01_OUTPUT"; E=$E01_OUTPUT
mkdir "$E/evidence" "$E/context-app" "$E/context-worker"
T=$(mktemp -d "$E/scratch.XXXXXX")
id="ylre01build-$(date +%s)-$$"; container=
clean() { rc=$?;trap - EXIT;set +e
 if [ -n "$container" ]; then docker rm "$container" >>"$E/evidence/cleanup.txt" 2>&1 || rc=72; fi
 rm -rf -- "$T"
 printf '%s %s\n' "$(date -u +%FT%TZ)" "$rc" >>"$E/evidence/cleanup.txt"
 echo "$rc" >"$E/evidence/result.exit";exit "$rc"; }
trap clean EXIT;trap 'exit 143' TERM;trap 'exit 130' INT
git archive --format=tar "$rev" >"$T/source.tar"
sha256sum "$T/source.tar" >"$E/evidence/source-tar.sha256"
tar -xf "$T/source.tar" -C "$T"
printf '%s\n%s\n%s\n' "$rev" "$tree" "$(git ls-tree -r "$rev"|wc -l)" >"$E/evidence/source.identity"
git ls-tree -r "$rev" >"$E/evidence/source.tree"
(cd "$T" && sha256sum backend/go.mod backend/go.sum frontend/package.json frontend/package-lock.json docs/openapi-v2-candidate.yaml backend/internal/api/browsercontract/generated.gen.go frontend/src/api/schemaV2.d.ts) >"$E/evidence/locks-and-api.sha256"
mkdir "$T/bin" "$T/go-build" "$T/npm" "$T/home"
cp -R --no-preserve=mode,ownership "$E01_NPM_CACHE/_cacache" "$T/npm/"
# All dependency/source inputs to Go mount read-only; compiler temp/cache and binaries are private.
common=(--rm --pull never --network none --user 1000:1000 --read-only --cap-drop ALL --security-opt no-new-privileges --pids-limit 384 --memory 3g --memory-swap 3g --cpus 3 --label org.ylreader.case=e01-local-build)
docker run "${common[@]}" --name "$id-go" --tmpfs /tmp:rw,nosuid,nodev,mode=1777,size=512m \
  --mount "type=bind,src=$T/backend,dst=/src,readonly" --mount "type=bind,src=$T/bin,dst=/out" \
  --mount "type=bind,src=$T/go-build,dst=/build" --mount "type=bind,src=$E01_GO_ROOT,dst=/go,readonly" \
  --mount "type=bind,src=$E01_GO_CACHE,dst=/modules,readonly" \
  -e HOME=/tmp -e GOPROXY=off -e GOSUMDB=off -e GOTOOLCHAIN=local -e GOENV=off -e GOTELEMETRY=off \
  -e 'CGO_ENABLED=0' -e GOCACHE=/build -e GOMODCACHE=/modules -e GOOS=linux -e GOARCH=amd64 -e GOAMD64=v1 \
  --workdir /src --entrypoint /bin/sh "$E01_HELPER_ID" -exc '
    umask 077
    test "$(/go/bin/go env GOVERSION)" = go1.27.5
    /go/bin/go version
    for spec in server:yreader backup:backup migrator:migrator sandboxworker:sandboxworker; do
      /go/bin/go build -mod=readonly -buildvcs=false -p 3 -trimpath -ldflags="-s -w" -o "/out/${spec#*:}" "./cmd/${spec%:*}"
    done
    /go/bin/go version -m /out/yreader
    /go/bin/go version -m /out/sandboxworker
  ' >"$E/evidence/go-build.log" 2>&1
docker run "${common[@]}" --name "$id-web" --tmpfs /tmp:rw,nosuid,nodev,mode=1777,size=256m \
  --mount "type=bind,src=$T/frontend,dst=/frontend" --mount "type=bind,src=$T/docs,dst=/docs,readonly" \
  --mount "type=bind,src=$T/npm,dst=/npm" --mount "type=bind,src=$E01_NODE_ROOT,dst=/node,readonly" \
  -e HOME=/tmp -e npm_config_cache=/npm -e npm_config_registry=https://registry.npmjs.org \
  --workdir /frontend --entrypoint /bin/sh "$E01_HELPER_ID" -exc '
    umask 077
    export PATH=/node/bin:$PATH
    test "$(node --version)" = v22.23.5
    test "$(npm --version)" = 10.9.9
    node --version; npm --version
    npm ci --offline --ignore-scripts --no-audit --no-fund
    npm run build
    test -s dist/index.html
  ' >"$E/evidence/web-build.log" 2>&1
cp "$T/bin/"{yreader,backup,migrator} "$E/context-app/"
cp "$T/bin/sandboxworker" "$E/context-worker/"
cp -r "$T/frontend/dist" "$E/context-app/dist"
# CA is copied from the already qualified R3 runtime image, pinned by exact config ID.
container=$(docker create --pull never --network none --label org.ylreader.case=e01-local-build "$E01_CA_PARENT_ID")
install -d -m0755 "$E/context-app/trust/ssl/certs"
docker cp "$container:/etc/ssl/certs/ca-certificates.crt" "$E/context-app/trust/ssl/certs/ca-certificates.crt"
docker rm "$container" >>"$E/evidence/cleanup.txt";container=
# DB helper mount consumes standard Unix bits; runtime public files are deliberately readable/executable.
find "$E/context-app" -type d -exec chmod 0555 {} +
find "$E/context-app/dist" -type f -exec chmod 0444 {} +
chmod 0555 "$E/context-app/"{yreader,migrator,backup} "$E/context-worker/sandboxworker"
chmod 0444 "$E/context-app/trust/ssl/certs/ca-certificates.crt"
chmod 0755 "$E/context-app/trust" "$E/context-app/trust/ssl" "$E/context-app/trust/ssl/certs"
chmod 0700 "$E/context-app"
cp "$T/scripts/release/Dockerfile.v2.app" "$E/context-app/Dockerfile"
cp "$T/scripts/release/Dockerfile.v2.worker" "$E/context-worker/Dockerfile"
for kind in app worker; do
 C="$E/context-$kind"
 (cd "$C";find . -type f -print0|LC_ALL=C sort -z|xargs -0 sha256sum) >"$E/evidence/$kind-context.sha256"
 (cd "$C";find . -printf '%m %y %p\n'|LC_ALL=C sort) >"$E/evidence/$kind-context-modes"
 name=ghcr.io/dgulan/ylreader
 if [ "$kind" = worker ];then name="$name-worker";fi
 tag="$name:e01-local-${rev:0:12}"
 docker build --no-cache --pull=false --network none --platform linux/amd64 \
   --label "org.opencontainers.image.revision=$rev" --label "org.ylreader.git.tree=$tree" \
   --label org.ylreader.release.channel=local-qualification-only \
   --iidfile "$E/evidence/$kind.iid" -t "$tag" "$C" >"$E/evidence/$kind-image-build.log" 2>&1
 docker image inspect "$tag" >"$E/evidence/$kind-image.json"
 # On the containerd store save --platform flattens the engine's index.
 # Resolve the platform manifest by the immutable engine index ID, not a mutable tag.
 engine_id=$(cat "$E/evidence/$kind.iid")
 docker image inspect --platform linux/amd64 "$engine_id" >"$E/evidence/$kind-platform-image.json"
 printf '%s\n' "$engine_id" >"$E/evidence/$kind-platform-source.iid"
 printf '%s\n' "$tag" >"$E/evidence/$kind.tag"
done
docker image save --platform linux/amd64 -o "$E/YLReader-v2-e01-local-amd64.tar" "$(cat "$E/evidence/app.tag")" "$(cat "$E/evidence/worker.tag")"
sha256sum "$E/YLReader-v2-e01-local-amd64.tar" >"$E/evidence/local-image-archive.sha256"
