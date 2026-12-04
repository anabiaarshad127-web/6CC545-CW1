# Environment of the final runs

All final transcripts were recorded on code commit `49a0abd` (`49a0abd0c07aacee8f93d6d47c3445a4d5b2d754`), on 2026-12-04, on a Linux amd64 build machine with Docker Engine 29.9.3 and Docker Compose v5.7.1:
`evidence/final/acceptance-run.txt`, `evidence/week08/compose-run.txt`, `evidence/week09/compose-secure-run.txt`, `evidence/week10/conflict-run.txt`.

## Go toolchain

| Where | Command | Result |
|---|---|---|
| Host (Go suites, `go run ./cmd/devcert`, `./cmd/devtoken`) | `go env GOVERSION GOTOOLCHAIN` | `go1.25.1 local` (linux/amd64, official distribution) |
| Build image (compiles `cmd/node` and `cmd/probe`, runs the `test` target) | `docker run --rm cw2-local/go:1.25.1-noble go env GOVERSION` | `go1.25.1` |
| `source/go.mod` | `go` line | `go 1.25.0` (no `toolchain` line) |

`GOTOOLCHAIN=local` means Go did not switch to or download another toolchain, so go1.25.1 built and tested everything in these transcripts. Older transcripts kept as history name their own versions: Go 1.24.7 (weekly checkpoint runs for Weeks 6 to 10, `go-checks.txt`) and Go 1.26.8 (`acceptance-run-1-port-flake.txt`).

## Base images

The build machine could not reach Docker Hub, so the two base images were built locally. The Dockerfile takes both as build arguments with the official defaults; the run set them in `.env` (not committed):

```
GO_IMAGE=cw2-local/go:1.25.1-noble        # default golang:1.27.3-bookworm
RUNTIME_IMAGE=cw2-local/runtime:noble     # default debian:bookworm-slim
```

| Image | ID | Contents |
|---|---|---|
| `cw2-local/go:1.25.1-noble` | `sha256:c0a5badab995…cc32` | Ubuntu 24.04 (debootstrap), gcc 13.3 and libc6-dev, the official go1.25.1 linux/amd64 tree in `/usr/local/go`, the module cache for `go.sum` preloaded, `GOPROXY=off`, `GOTOOLCHAIN=local` |
| `cw2-local/runtime:noble` | `sha256:124a411ef3f9…9891` | Ubuntu 24.04 minimal (debootstrap) |

With registry access, deleting the two lines from `.env` and running `bash scripts/final-acceptance.sh` repeats everything with the official images.

## Notes

- The scripts were run with the proxy variables of the build machine cleared, so `curl` reached the containers directly.
- `staticcheck` could not be installed because the Go module proxy is blocked on the build machine; `go vet ./...` and `gofmt -l .` are the static checks in the transcripts.
- The Week 8, Week 9 and final scripts start from empty volumes (`down -v`), as a fresh checkout would.
- `acceptance-run-1-port-flake.txt` is an earlier, unedited run in which one Week 10 node test failed once because the test helper picked ports in the ephemeral range; the helper was fixed before the final runs.
