# CW2 evidence record — Week 8

Student number: (to be added)
Week and task: Week 8, Tasks 8.1 to 8.8 (CW2-AT3; restart and shutdown support CW2-AT7)
Immutable tag and full commit hash: `week08` (hash: `git rev-parse week08`)
Date/time and timezone: 2026-12-02, Asia/Karachi (UTC+05:00)
OS, architecture, go version, CGO_ENABLED, C compiler: linux/amd64, go1.24.7, CGO_ENABLED=1, gcc 13.3.0 (build machine)
Docker/Compose versions and image digest where relevant: Container runs: Docker Engine 29.9.3, Compose v5.7.1, with locally built base images because Docker Hub was unreachable (`evidence/final/container-environment.md`).

## Component and configuration boundary (Tasks 8.1, 8.2)

Constructed once per node in `Wire`: the status, peer registry, catalogue, event bus with its consumers, the store (one per `DATA_DIR`), the gRPC server and the listeners. Created per request: HTTP handlers' request state only. There is no central coordinator: seeds are only first contacts. Configuration contract: `docs/api-and-protocols.md`, "Week 8". Precedence: flag, then environment, then local default.

## Exact commands and working directory

From `source/`: `sh scripts/check-cw2.sh smoke`, the acceptance and race runs for events and storage (including the supplied `recovery_contract_test.go`), `go test -race ./internal/app ./internal/storage -run Week08 -count=1 -v`, the full ordinary, race and race-plus-acceptance suites, `go vet ./...`, `gofmt -l .` (`test-output.txt`).

From the submission root: `docker compose config --quiet` and `docker compose config` (`compose-config.txt`); the supplied `deploycheck` and `probe`, then three real node processes configured only through the Compose environment variables (`local-three-nodes.txt`).

## Expected behaviour and requirement

CW2-AT3: a valid Compose configuration and three distinct real nodes with their own identity and storage that communicate by advertised address. CW2-AT7: bounded failure of a remote call to a stopped peer, clean stop, restart with documented persistence.

## Observed output

- Supplied tests: the storage and events contract tests and `TestRecoverCommittedData` passed with `-race`. All suites passed, including `go test -race -tags acceptance ./...`.
- Added tests: configuration from the environment, flag precedence and an unchanged loopback default; ten invalid deployment settings refused (no data directory, `0.0.0.0` or a path in an advertised address, a bad host name, a bad limit, a non-loopback TCP socket, a non-loopback seed in local mode); three real nodes where node-b's seed starts late and is registered after retries; persistence across a restart, isolation between two data folders and an empty fresh folder; recovery that removes a leftover temporary file and skips a symlink to a file outside the root, a folder, an invalid name and an oversized file; recovery re-hashing a file changed while stopped.
- `docker compose config --quiet` succeeded. The rendered file shows three services from one build with `APP_PACKAGE: ./cmd/node`, distinct `NODE_ID`, `DATA_DIR=/data` on volumes `data-a`, `data-b`, `data-c`, seeds in a ring, and host ports `127.0.0.1:8081`–`8083` only.
- Setup probe: `deploycheck` answered `{"assessment_ready":false,"mode":"deployment-scaffold-only",…}`. This is plumbing evidence only.
- Real node (`local-three-nodes.txt`): three processes configured only by environment variables; `probe` exited 0 for each and each `/healthz` reported its own ID. node-c started 3 s late: node-b logged `seed not reachable yet; will retry` and then `seed registered … attempt 5`. Each node listed its seed in `/v1/peers`. node-a read node-b's catalogue over gRPC. A file written to node-a (`f5415303…97c0`) was absent from node-b's catalogue and folder. After SIGTERM node-b logged `stopped cleanly`; node-a's `/healthz` stayed 200 and `/v1/remote-files?peer_id=node-b` failed with 503 `remote_unavailable` in about 1 ms; after node-b restarted the same call worked. A simulated crash file `.tmp-crash01` was removed when node-a restarted, and the catalogue was rebuilt with the same hash. All three nodes logged `stopped cleanly`.

Pass / fail / not run: pass for the Go suites, `compose config`, the process run and the container run. `scripts/week08-compose-check.sh` (`compose-run.txt`, run later on the final commit) showed: `deploycheck` healthy on all three; the image `test` target (race detector inside the build image) passed; three real nodes healthy with their own IDs; node-a registered node-b by service name and listed its catalogue over gRPC; a file on node-a was absent from node-b; with node-b stopped node-a stayed 200 and the remote call failed with `remote_unavailable` in 3 ms; after `restart` and after `down`/`up` node-a still listed the file from its volume.

## Interpretation and limits

- `/healthz` proves local readiness (storage recovered, HTTP listening). It does not prove authentication, transfer or cluster convergence, and it deliberately ignores peers.
- Docker DNS gives reachability. A seed's reported node ID is an unauthenticated claim in this closed-lab week; Week 9 binds identities to certificates.
- The process run used 127.0.0.1 with different ports instead of service names, so it shows the configuration and behaviour but not Docker networking itself. The container script covers that.
- `docker compose down -v` deletes the volumes and is kept out of the normal workflow.

## Design decision and alternative

The deployment mode is triggered by a non-loopback listener and then requires a data folder and real advertised addresses. The alternative, removing the loopback check, would have let a mistyped address expose a node. Seeds are retried with a fixed bound instead of a Compose `depends_on` chain, because equal peers must tolerate any start order and later restarts.

## Build environment

Process run and Go suites recorded with Go 1.24.7 and gcc. The container run used Go 1.26.8 inside the locally built image (see `evidence/final/container-environment.md`). The repository's `go.mod` and `go.sum` were not changed.

## AI/source acknowledgement

Supplied Week 8 pack (`Dockerfile`, `compose.yaml`, `.dockerignore`, `.env.example`, `GITIGNORE_APPEND.txt`, `cmd/deploycheck`, `cmd/probe`, `recovery_contract_test.go`); Docker Compose networking and health check documentation; Go `os/signal`. I received partial support from AI with this week's work and checked the code and results myself.

No tokens, passwords, real personal data or private keys are in this record.

## Rerun after review (commit c3d693e, Go 1.25.1 build image)

`compose-run.txt` was recorded again with `scripts/week08-compose-check.sh`.
- Three containers ran the real node (`APP_PACKAGE=./cmd/node`), all healthy. Each had its service name as a network alias and its own volume: `cw2-lab_data-a`, `-b` and `-c` mounted on `/data`.
- node-a reached node-b over gRPC by service name (`node-b:9090`).
- With node-b stopped, node-a stayed healthy and returned `remote_unavailable`.
- After all three containers were stopped and started, `w8.txt` on node-a kept SHA-256 `f5415303…97c0`. It was still there after `down` and `up`.
- The `test` target (`go test -race ./...`) passed inside the build image.
