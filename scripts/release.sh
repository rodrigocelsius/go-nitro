#!/usr/bin/env bash
# Tag every publishable module of this multi-module repo for a release.
#
# Go resolves a nested module from tags prefixed by its directory, so v3.0.0 of
# github.com/rodrigocelsius/go-nitro/core/v3 is the git tag "core/v3.0.0" (the
# framework, at the root, is plain "v3.0.0"). modsync keeps every internal
# require at the version of cmd/nitrogen/framework_version.go.
#
#   scripts/release.sh v3.0.0          # dry run: prints the tags
#   scripts/release.sh v3.0.0 --push   # creates and pushes them
set -euo pipefail

VERSION="${1:?usage: release.sh vX.Y.Z [--push]}"
PUSH="${2:-}"
[[ "$VERSION" =~ ^v3\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "version must be v3.x.y (module paths end in /v3)"; exit 1; }

cd "$(git rev-parse --show-toplevel)"
[[ -z "$(git status --porcelain)" ]] || { echo "working tree not clean"; exit 1; }

# Requires and replaces must be what modsync generates.
go run ./internal/tools/modsync -check

# Publishable modules: everything except the examples and the benchmarks.
mapfile -t DIRS < <(go run ./internal/tools/modsync -list | grep -vE '^(examples/|benchmarks$)')

# The CLI scaffolds projects that require this release.
fv=$(sed -nE 's/^const frameworkVersion = "(.*)"$/\1/p' cmd/nitrogen/framework_version.go)
[[ "$fv" == "$VERSION" ]] || { echo "cmd/nitrogen/framework_version.go is $fv, not $VERSION"; exit 1; }

bv=$(sed -nE 's/^const Version = "(.*)"$/v\1/p' adapters/fasthttp/banner.go)
[[ "$bv" == "$VERSION" ]] || { echo "adapters/fasthttp/banner.go is $bv, not $VERSION"; exit 1; }

# A tag must point at a commit that is on main.
if [[ "$PUSH" == "--push" ]]; then
  git fetch -q origin main
  [[ "$(git rev-parse HEAD)" == "$(git rev-parse FETCH_HEAD)" ]] || { echo "HEAD is not origin/main"; exit 1; }
fi

# Binaries installed with `go install …@version` (no replace allowed in their
# go.mod) are tagged in a second phase, once the libraries they require exist.
CLIS=(cmd/nitrogen)
is_cli() { local x; for x in "${CLIS[@]}"; do [[ "$1" == "$x" ]] && return 0; done; return 1; }

# Only the tags created here are pushed, not every local tag.
TAGS=()
push_tags() { git push --atomic origin "${TAGS[@]/#/refs/tags/}"; TAGS=(); }

tag_dir() {
  local d="$1" tag
  if [[ "$d" == "." ]]; then tag="$VERSION"; else tag="$d/$VERSION"; fi
  if [[ "$PUSH" == "--push" ]]; then
    git tag -a "$tag" -m "$tag"
    TAGS+=("$tag")
  else
    echo "would tag: $tag"
  fi
}

# Phase 1: libraries.
for d in "${DIRS[@]}"; do
  is_cli "$d" || tag_dir "$d"
done
[[ "$PUSH" == "--push" ]] && push_tags

# Phase 2: CLIs — resolve go.sum against the just-published libraries.
for d in "${CLIS[@]}"; do
  [[ -f "$d/go.mod" ]] || continue
  if [[ "$PUSH" == "--push" ]]; then
    (cd "$d" && GOWORK=off GOPROXY=direct GONOSUMDB=github.com/rodrigocelsius/go-nitro GOFLAGS=-mod=mod go mod tidy)
    if [[ -n "$(git status --porcelain "$d")" ]]; then
      git add "$d/go.mod" "$d/go.sum"
      git commit -m "chore(release): pin $d dependencies to $VERSION"
      git push origin HEAD:main
    fi
  fi
  tag_dir "$d"
done
[[ "$PUSH" == "--push" ]] && push_tags && echo "pushed ${#DIRS[@]} tags"
exit 0
