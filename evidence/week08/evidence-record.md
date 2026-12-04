# CW2 evidence record: Week 8, distributed objects and components

| Field | Value |
|---|---|
| Week | Week 8, Tasks 8.1 to 8.8 (CW2-AT3; restart and shutdown support CW2-AT7) |
| Repository URL | private repository named in `repository.txt` |
| Immutable tag | `week08` |
| Commit hash | `0001567797b148d94d4a822cc7dd615d807e8f7e` |
| Go version / OS | go1.24.7 linux/amd64, CGO_ENABLED=1, gcc 13.3.0 for the Go suites and the process run (checkpoint, 2026-12-02, Asia/Karachi). Container runs: Docker Engine 29.9.3, Compose v5.7.1, go1.25.1 in the build image (`evidence/final/container-environment.md`) |
| Protocol Buffers compiler | protoc 36.2 (`v7.36.2` in the generated-file headers), protoc-gen-go v1.36.6, protoc-gen-go-grpc v1.5.1. Not installed on the CW2 build machine; nothing was regenerated this week |
| Evidence files | `test-output.txt`, `compose-config.txt`, `local-three-nodes.txt`, `compose-run.txt` (container run, recorded again on the final code) |

## Commands actually executed

From `source/`, on the checkpoint (`test-output.txt`):

```
sh scripts/check-cw2.sh smoke
go test -tags acceptance ./internal/events ./internal/storage -count=1 -timeout 30s -v
go test -race -tags acceptance ./internal/storage -count=1 -timeout 60s
go test -race ./internal/app ./internal/storage -run Week08 -count=1 -v
go test ./... -count=1 -timeout 60s
go test -race ./... -count=1 -timeout 120s
go test -race -tags acceptance ./... -count=1 -timeout 120s
go vet ./... && gofmt -l .
```

From the submission root (`compose-config.txt`):

```
docker compose config --quiet && echo valid
docker compose config
```

Three real node processes configured only by the Compose environment variables (`local-three-nodes.txt`):

```
NODE_ID=node-a HTTP_ADDR=0.0.0.0:8081 GRPC_ADDR=0.0.0.0:9091 HTTP_ADVERTISE=... GRPC_ADVERTISE=... DATA_DIR=data-a PEER_SEEDS=... node   (and node-b, node-c)
probe -url http://127.0.0.1:808{1,2,3}/healthz; curl -s .../healthz; curl -s .../v1/peers
curl -s "http://127.0.0.1:8081/v1/remote-files?peer_id=node-b"
PUT w8.txt to node-a; GET /v1/files on node-b; ls data-a/files data-b/files
stop node-b; GET remote-files again; start node-b; GET again
printf partial > data-a/files/.tmp-crash01; restart node-a; GET /v1/files; ls -A data-a/files
```

Containers (`compose-run.txt`, `bash scripts/week08-compose-check.sh`): `docker compose up --build` for the supplied `deploycheck` probe, then the image `test` target (`go test -race ./...` inside the build image), then the real node (`APP_PACKAGE=./cmd/node`). After that:

```
docker compose config --quiet
docker compose up --build -d
docker compose ps
curl -s http://127.0.0.1:808{1,2,3}/healthz
curl -s http://127.0.0.1:8081/v1/peers
curl -s http://127.0.0.1:8081/v1/diagnostics   (added in the final rerun)
curl -s 'http://127.0.0.1:8081/v1/remote-files?peer_id=node-b'
PUT w8.txt to node-a; GET /v1/files on node-b
docker volume ls; docker inspect (aliases and mounts)
docker compose stop node-b; GET remote-files on node-a; docker compose start node-b
docker compose stop; docker compose start; GET w8.txt from node-a
docker compose restart node-a; docker compose logs; docker compose down; docker compose up -d
```

## Observed results

**The image builds.** `docker compose up --build` built the multi-stage image from the `Dockerfile`:
- a build stage on the Go image;
- a `test` stage, where `go test -race ./...` passed inside the build image;
- a runtime stage running as user 65532.

The base images and their local digests are listed at the top of `compose-run.txt`.

**Three separate nodes, each with its own identity and storage.**
- `docker compose config --quiet` succeeded.
- The rendered file shows three services built from one image with `APP_PACKAGE: ./cmd/node`.
- Each service has its own `NODE_ID`, `DATA_DIR=/data` on its own volume (`data-a`, `data-b`, `data-c`), seeds in a ring (a→b, b→c, c→a), and a host port on `127.0.0.1:8081`–`8083` only.
- All three containers were healthy. `/healthz` returned `node-a`, `node-b` and `node-c`.
- `docker inspect` showed each container with its service name as a network alias and its own volume mounted on `/data`.

**The nodes communicate.**
- node-a registered node-b from `PEER_SEEDS` (`node-b:9090`).
- node-a read node-b's catalogue over gRPC by service name (`/v1/remote-files?peer_id=node-b`).
- A file uploaded to node-a was absent from node-b, because each node has separate storage and Week 8 has no replication yet.
- In the final rerun, node-a's diagnostic snapshot (`/v1/diagnostics`, added at final integration) reported 1 known and available peer (node-b, `online`), its stored files and its event counters.

**Failure of a peer.** With node-b stopped, node-a's `/healthz` stayed 200, and the remote call failed with 503 `remote_unavailable` in about 3 ms. After node-b started again, the same call worked.

**Data survives a restart.**
- After all three containers were stopped and started, node-a returned `w8.txt` with SHA-256 `f5415303…97c0`, the same as the upload.
- The file was still there after `restart node-a` and after `down` and `up`.
- In the process run, a simulated crash file `.tmp-crash01` was removed when node-a restarted, and the catalogue was rebuilt with the same hash.
- Every container logged `stopped cleanly` on each stop.

**Go suites.**
- The supplied `TestRecoverCommittedData` and the storage and event contract tests passed with `-race`.
- My tests covered configuration from the environment, flag precedence, ten refused deployment settings, a late seed registered after retries, persistence across a restart, isolation of two data folders, and recovery that removes temporary files, skips unsafe entries and re-hashes a changed file. All suites passed, including `go test -race -tags acceptance ./...`.

**Deployment diagram.** `docs/cw2-architecture.png` (source `docs/cw2-architecture.dot`) and `docs/deployment.md` were checked against the files actually deployed:
- `compose.yaml` and `compose.secure.yaml`;
- three services on one bridge network;
- one named volume per node;
- the published host ports and the seed ring.

## Design decision and alternative

Every node is built from one image and is configured only from outside (flag, then environment, then local default), so the three nodes differ only in their environment and volume. There is no central coordinator: a seed is only a first contact. The deployment mode starts when a node listens on a non-loopback address, and from then on it requires a data folder and real advertised addresses.

Two alternatives were considered:
- Removing the loopback check would have let a mistyped address expose a node.
- A Compose `depends_on` chain would have fixed the start order. Seeds are instead retried with a fixed bound, because equal peers must tolerate any start order and later restarts.

## Remaining limitations

- `/healthz` proves local readiness only (storage recovered, HTTP listening). It does not prove authentication, transfer or convergence, and it deliberately ignores peers.
- In Week 8, a seed's node ID is an unauthenticated claim. Week 9 binds identities to certificates.
- The process run used 127.0.0.1 with different ports instead of service names. The container run covers Docker networking.
- Docker Hub was not reachable from the build machine, so the base images were built locally from the official Go 1.25.1 release and Ubuntu 24.04 (`evidence/final/container-environment.md`). A marker with Docker Hub can use the defaults in the `Dockerfile` instead.
- `docker compose down -v` deletes the volumes and is not part of the normal workflow.

## Sources and AI-use disclosure

- Supplied Week 8 pack: `Dockerfile`, `compose.yaml`, `.dockerignore`, `.env.example`, `cmd/deploycheck`, `cmd/probe` and `recovery_contract_test.go`.
- Docker documentation on multi-stage builds, Compose networking and health checks; Go `os/signal`.

Generative AI tools helped with parts of this week's code, scripts and wording. I checked every suggestion by running the Go suites, the process run and the container script above, and by comparing the rendered `docker compose config` with the diagram.

No tokens, passwords, real personal data or private keys are in this record.
