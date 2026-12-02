# Environment of the container runs

The container transcripts (`evidence/week08/compose-run.txt`, `evidence/week09/compose-secure-run.txt`, `evidence/final/acceptance-run*.txt`) were recorded on a Linux build machine with Docker Engine 29.9.3 and Docker Compose v5.7.1. That machine could not reach Docker Hub or the Go download servers, so two base images were built locally instead of being pulled:

| Dockerfile reference | Used instead | How it was built |
|---|---|---|
| `GO_IMAGE` (`golang:1.27.3-bookworm`) | `cw2-local/go:1.26.8-noble` (`sha256:d28f0070…1278`) | Ubuntu 24.04 minimal (debootstrap from archive.ubuntu.com) with the Ubuntu packages `golang-1.26-go` 1.26.8, `gcc` and `libc6-dev`; the project's module cache was preloaded and `GOPROXY=off`, so the build used exactly the versions in `go.sum`. |
| runtime `debian:bookworm-slim` | `cw2-local/runtime:noble` (`sha256:124a411e…9891`) | Ubuntu 24.04 minimal (debootstrap). |

Only these two lines of the Dockerfile were changed, in a scratch copy of the repository; the committed Dockerfile is unchanged:

```diff
-ARG GO_IMAGE=golang:1.27.3-bookworm
+ARG GO_IMAGE=cw2-local/go:1.26.8-noble
-FROM debian:bookworm-slim AS runtime
+FROM cw2-local/runtime:noble AS runtime
```

That is why the final transcript reports "working tree has uncommitted changes". `.env` set `GO_IMAGE` to the same local image. Everything else (Compose files, scripts, source) is the committed version.

Go 1.26 is a supported release branch (1.26.10 is the current patch listed in the Final Integration Guide; this machine had 1.26.8 from Ubuntu). The approved lab toolchain is 1.27.x. A rerun with the official images only needs `.env` without the `GO_IMAGE` override and `bash scripts/final-acceptance.sh`.

The Go section of `acceptance-run*.txt` ran on the host with the same Go 1.26.8 and the committed `go.mod` (`go 1.25.0`). Earlier weekly Go transcripts used Go 1.24.7 with a substitute module file, as their records say.

`acceptance-run-1-port-flake.txt` is the first final run. Its non-race acceptance suite failed one Week 10 node test after 1.2 s (the filtered transcript does not show the message), while the race suite and the container checks passed. It did not reproduce in more than 70 later runs. The most likely cause was the test helper choosing listener ports in the ephemeral range, where an outgoing connection of an already running node could take a port reserved for a node started later. The helper now uses unique ports below that range (commit "Final checks: test port allocation…"). `acceptance-run.txt` is the rerun on that commit.
