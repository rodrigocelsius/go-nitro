# Releasing

Nitro is a multi-module repository. Every module has its own `go.mod`, its path ends in `/v3`, and all of them are
released together with the same version.

| Module | Path | Git tag |
|---|---|---|
| framework (root) | `github.com/rodrigocelsius/go-nitro/v3` | `v3.0.0` |
| any other | `github.com/rodrigocelsius/go-nitro/<dir>/v3` | `<dir>/v3.0.0` |

## Steps

1. Move the `Unreleased` notes of `CHANGELOG.md` to the new version and make sure CI is green.
2. Set the version in `cmd/nitrogen/framework_version.go` and `adapters/fasthttp/banner.go`, and run `make mods`: it writes that version in every
   internal `require` and regenerates the `replace` blocks.
3. `scripts/release.sh v3.0.0` (dry run: prints the tags) → `scripts/release.sh v3.0.0 --push`.
4. Verify from a clean directory:
   ```bash
   mkdir /tmp/t && cd /tmp/t && go mod init t
   go get github.com/rodrigocelsius/go-nitro/v3@v3.0.0
   go install github.com/rodrigocelsius/go-nitro/cmd/nitrogen/v3@v3.0.0
   ```

A pushed tag is permanent: the Go module proxy keeps it even if it is deleted here. A mistake is fixed with a new
version, never by moving the tag.

`replace` directives only serve local development; consumers ignore them and resolve everything from tags.

**CLI (`cmd/nitrogen`)** is the exception: `go install …@version` rejects a `go.mod` with `replace`, so the CLI uses
`cmd/nitrogen/go.work` for local development. `release.sh` tags the libraries first, then runs `go mod tidy` for the
CLI against the published tags (committing `go.sum` when it changes) and tags `cmd/nitrogen/vX.Y.Z` last.
