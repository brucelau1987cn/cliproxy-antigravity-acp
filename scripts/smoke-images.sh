#!/usr/bin/env bash
set -euo pipefail
image="${1:?image repository}"; version="${2:?version}"; revision="${3:?commit}"
root="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-.}}/acp-smoke.XXXXXX")"
name="acp-smoke-${RANDOM}-$$"
cleanup() {
  original_status=$?
  trap - EXIT
  docker container rm -f "$name" >/dev/null 2>&1 || true
  # GitHub runners cannot traverse 0700 files owned by UID 10001.
  docker run --rm --user 0:0 --entrypoint /bin/sh -v "$root:/state" "$image:$version" \
    -c 'chown -R '"$(id -u):$(id -g)"' /state; chmod -R u+rwX /state' >/dev/null 2>&1 || true
  python3 -c 'import pathlib,shutil,sys; p=pathlib.Path(sys.argv[1]); assert p.name.startswith("acp-smoke."); shutil.rmtree(p)' "$root" || true
  exit "$original_status"
}
trap cleanup EXIT
for tag in "$version" "cpa-$version"; do
  docker pull "$image:$tag"
  test "$(docker image inspect "$image:$tag" --format '{{.Architecture}}')" = amd64
  test "$(docker image inspect "$image:$tag" --format '{{index .Config.Labels "org.opencontainers.image.revision"}}')" = "$revision"
done
mkdir -p "$root/home"
openssl rand -hex 32 > "$root/token"
# Existing root-owned bind mounts must be provisioned for the fixed unprivileged UID.
docker run --rm --user 0:0 --entrypoint /bin/sh -v "$root:/state" "$image:$version" \
  -c 'chown -R 10001:10001 /state/home /state/token; chmod 700 /state/home; chmod 400 /state/token'
docker run -d --name "$name" --read-only --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /work:uid=10001,gid=10001,mode=0700 --tmpfs /tmp:uid=10001,gid=10001,mode=1777 \
  -v "$root/home:/home/acp" -v "$root/token:/run/acp-token:ro" "$image:$version" >/dev/null
healthy=false
for ((i=0;i<90;i++)); do
  if docker exec "$name" /usr/local/bin/acp-healthcheck; then healthy=true; break; fi
  if [[ "$(docker inspect "$name" --format '{{.State.Running}}')" != true ]]; then
    docker logs "$name"; exit 1
  fi
  sleep 2
done
[[ "$healthy" == true ]]
docker exec "$name" /bin/sh -c 'for binary in /home/acp/.cpa-cli/agy-*; do "$binary" --version; done'
python3 scripts/smoke-cpa.py "$image" "$version" "$name" "$root"
# Also verify the bundled artifact filename.
docker run --rm --entrypoint /bin/sh "$image:cpa-$version" -c 'test -s /opt/acp/plugins/linux/amd64/antigravity-acp-v'"$version"'.so && /CLIProxyAPI/CLIProxyAPI -h' >/dev/null
printf 'Published Bridge bootstrap/health and CPA plugin artifact: PASS\n'
