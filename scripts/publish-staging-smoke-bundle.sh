#!/usr/bin/env bash
set -euo pipefail

[[ "$IMAGE" == ghcr.io/frecklelabs/underwraps && "$DIGEST" =~ ^sha256:[0-9a-f]{64}$ && "$SHA" =~ ^[0-9a-f]{40}$ ]]
[[ "$(git rev-parse HEAD)" == "$SHA" ]]
index="$IMAGE@$DIGEST"
platform=$(docker buildx imagetools inspect --raw "$index" | jq -er '
  [.manifests[] | select(.platform.os == "linux" and .platform.architecture == "amd64")]
  | select(length == 1) | .[0].digest')
[[ "$platform" =~ ^sha256:[0-9a-f]{64}$ ]]
ref="$IMAGE@$platform"
scratch=$(mktemp -d)
container=""
trap 'if [[ -n "$container" ]]; then docker rm "$container" >/dev/null; fi; rm -rf "$scratch"' EXIT

docker pull --platform linux/amd64 "$ref"
[[ "$(docker inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$ref")" == "$SHA" ]]
container=$(docker create --platform linux/amd64 --network none "$ref")
docker cp "$container:/underwraps" "$scratch/underwraps"
docker cp "$container:/product-preview" "$scratch/product-preview"
[[ -s "$scratch/underwraps" && -x "$scratch/underwraps" && -s "$scratch/product-preview" && -x "$scratch/product-preview" ]]
docker cp "$container:/profile" "$scratch/profile"
[[ "$(find "$scratch/profile" -mindepth 1 -printf '%y %P\n' | LC_ALL=C sort)" == $'f smoke-lists.mjs\nf staging-profile.mjs' ]]
cmp "$scratch/profile/smoke-lists.mjs" web/tests/smoke-lists.mjs
cmp "$scratch/profile/staging-profile.mjs" web/tests/staging-profile.mjs
docker cp "$container:/staging-package.json" "$scratch/staging-package.json"
cmp "$scratch/staging-package.json" web/package.json

browser_version=$(jq -er '.devDependencies["@playwright/test"]' "$scratch/staging-package.json")
[[ "$browser_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
stamp=$(git show -s --format=%cI "$SHA" | date -u -f - +%Y%m%dT%H%M%SZ)
profile_hash() {
  sha256sum < "$1" | cut -d ' ' -f 1
}
fingerprint=$(
  printf '%s\n' "$(profile_hash "$scratch/profile/smoke-lists.mjs")" \
    "$(profile_hash "$scratch/profile/staging-profile.mjs")" "$(profile_hash "$scratch/staging-package.json")" |
    openssl dgst -sha256 -binary | basenc --base64url -w0 | tr -d '='
)
[[ "$fingerprint" =~ ^[A-Za-z0-9_-]{43}$ ]]
tag="staging-v1-pw$browser_version-main-$stamp-$SHA-$fingerprint"
[[ ${#tag} -le 128 ]]
docker buildx imagetools create --prefer-index=false --tag "$IMAGE:$tag" "$ref"
printf 'digest=%s\n' "$platform" >> "$GITHUB_OUTPUT"
printf 'Published staging bundle `%s:%s` at `%s` (linux/amd64)\n' "$IMAGE" "$tag" "$platform" >> "$GITHUB_STEP_SUMMARY"
