#!/usr/bin/env bash
set -euo pipefail

image=ghcr.io/frecklelabs/underwraps
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ && "$GITHUB_RUN_ID" =~ ^[1-9][0-9]*$ && "$GITHUB_RUN_ATTEMPT" =~ ^[1-9][0-9]*$ ]]
[[ "$(git rev-parse HEAD)" == "$GITHUB_SHA" ]]
[[ "$APP_ATTEMPT" == "$GITHUB_RUN_ATTEMPT" && "$FETCHER_ATTEMPT" == "$GITHUB_RUN_ATTEMPT" ]]
for digest in "$APP_DIGEST" "$FETCHER_DIGEST" "$BUNDLE_DIGEST" "$PROFILE_DIGEST"; do
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]
done

scratch=$(mktemp -d)
containers=()
cleanup() {
  if ((${#containers[@]})); then docker rm "${containers[@]}" >/dev/null || true; fi
  rm -rf -- "$scratch"
}
trap cleanup EXIT

load() {
  local ref="$image@$1"
  docker pull --platform linux/amd64 "$ref" >/dev/null
  [[ "$(docker image inspect --format '{{.Os}}/{{.Architecture}} {{index .Config.Labels "org.opencontainers.image.revision"}}' "$ref")" == "linux/amd64 $GITHUB_SHA" ]]
  container=$(docker create --platform linux/amd64 --network none "$ref")
  containers+=("$container")
}

load "$APP_DIGEST"
docker cp "$container:/underwraps" "$scratch/app"
load "$FETCHER_DIGEST"
docker cp "$container:/product-preview" "$scratch/fetcher"
load "$BUNDLE_DIGEST"
docker cp "$container:/underwraps" "$scratch/staging-app"
docker cp "$container:/product-preview" "$scratch/staging-fetcher"
[[ -s "$scratch/app" && -x "$scratch/app" && -s "$scratch/fetcher" && -x "$scratch/fetcher" ]]
cmp -s "$scratch/app" "$scratch/staging-app"
cmp -s "$scratch/fetcher" "$scratch/staging-fetcher"

printf 'Promotion publication shadow: sha=%s run=%s attempt=%s app=%s fetcher=%s bundle=%s profile=%s\n' \
  "$GITHUB_SHA" "$GITHUB_RUN_ID" "$GITHUB_RUN_ATTEMPT" "$APP_DIGEST" "$FETCHER_DIGEST" "$BUNDLE_DIGEST" "$PROFILE_DIGEST" |
  tee -a "$GITHUB_STEP_SUMMARY"
