# CW1 — Distributed Applications and Web Services

## Project overview

This repository contains my cumulative coursework project for the Distributed Applications and Web Services module. The application has been developed through five weekly checkpoints.

The project includes node configuration, HTTP health and status endpoints, peer registration, file metadata catalogues, TCP and UDP messaging, and gRPC communication using Protocol Buffers to request metadata from a remote node.

This project is a coursework prototype for demonstrating distributed application concepts. It exchanges file metadata rather than transferring actual file contents.

## Repository


To clone the repository, run:

```bash
git clone
```

If the repository has already been cloned, open a terminal in the existing project directory.

## Project structure

- `source/` — Go application source code, tests, scripts and test data.
- `repository.txt` — Repository information and final checkpoint reference.
- `cw1-commentary.pdf` — Technical commentary for the coursework.
- `implementation-log.md` — Development decisions, testing and AI-use records.
- `evidence/week01/evidence-record.md` — Week 1 checkpoint evidence.
- `evidence/week02/evidence-record.md` — Week 2 checkpoint evidence.
- `evidence/week03/evidence-record.md` — Week 3 checkpoint evidence.
- `evidence/week04/evidence-record.md` — Week 4 checkpoint evidence.
- `evidence/week05/evidence-record.md` — Week 5 checkpoint evidence.
- `evidence/final-integration/evidence-record.md` — Final integration evidence.
- `evidence/week06/evidence-record.md` — Week 6 checkpoint evidence (CW2).
- `evidence/week07/evidence-record.md` — Week 7 checkpoint evidence (CW2).
- `evidence/week08/evidence-record.md` — Week 8 checkpoint evidence (CW2).
- `Dockerfile`, `compose.yaml`, `.dockerignore`, `.env.example` — Week 8 deployment (from the supplied Week 8 pack).
- `docs/deployment.md` — Compose layout, ports, volumes and health check.
- `scripts/` — Repeatable Docker checks, run from the submission root.
- `docs/architecture.png` — Architecture diagram.
- `docs/api-and-protocols.md` — HTTP API, messaging and gRPC documentation.
- `docs/test-results.txt` — Recorded test results.
- `source/docs/week01-design-note.md` — Week 1 design note.
- `source/docs/week03-architecture.md` — Week 3 architecture documentation.
- `source/NOTICE_CW2.md`, `source/docs/cw2-integration.md`, `source/docs/evidence-record-cw2.md`, `source/scripts/check-cw2.sh` — Supplied CW2 teaching material (overlay notice, integration guide, evidence template, check script).

Check that all assessment-required files are present in the submission package before submitting.

## Prerequisites

For building and testing, you need:

- Go 1.25.0 or a compatible later version.
- A terminal with shell support.
- A supported operating system.

The project has been tested on macOS. The recorded environment and results are described in the coursework evidence.

The generated Protocol Buffers files are included in the project. The `protoc` compiler and Go protobuf generators are required only if the generated files need to be recreated.

## Build and test

From the repository root, enter the Go module directory:

```bash
cd source
```

Build the application:

```bash
go build ./...
```

Run the test suite:

```bash
go test ./... -count=1 -timeout 30s
```

Run the tests with the race detector:

```bash
go test -race ./... -count=1 -timeout 30s
```

Check the code:

```bash
go vet ./...
```

Verify the Go modules:

```bash
go mod verify
```

Run the project check script:

```bash
sh scripts/check.sh
```

The check script runs the build, tests and static checks specified in the script. It does not replace the separate race-detector and module-verification commands.

Refer to `docs/test-results.txt` for recorded results. Run the commands again against the checkout being submitted if you need to verify its current state.

## Running the nodes

Start each node in a separate terminal. Run the commands below from the repository root.

**Terminal 1 — Node A**

```bash
sh source/scripts/run-node-a.sh
```

**Terminal 2 — Node B**

```bash
sh source/scripts/run-node-b.sh
```

The scripts build and start the nodes using their configured settings. Keep both terminals open while testing.

Both nodes use loopback addresses for local testing.

| Service | Node A | Node B |
|---|---|---|
| HTTP | `127.0.0.1:8081` | `127.0.0.1:8082` |
| TCP | `127.0.0.1:8181` | `127.0.0.1:8182` |
| UDP | `127.0.0.1:8281` | `127.0.0.1:8282` |
| gRPC | `127.0.0.1:9091` | `127.0.0.1:9092` |

## Checking node health

With both nodes running, open a third terminal, navigate to your cloned repository, and enter the `source/` directory. Replace the example path below with the actual location of your repository.

```bash
cd /path/to/-CW1/source
```

Replace `/path/to/-CW1` with the actual location of your project.

Check Node A:

```bash
go run ./cmd/request -url http://127.0.0.1:8081/healthz
```

Check Node B:

```bash
go run ./cmd/request -url http://127.0.0.1:8082/healthz
```

A successful health request returns HTTP 200 and a JSON response containing the node identity and an `ok` status.

## HTTP endpoints

The application provides the following endpoints:

| Endpoint | Purpose |
|---|---|
| `/healthz` | Checks node health and reports its identity. |
| `/v1/status` | Reads or updates the simulated node status. |
| `/v1/files` | Lists local file metadata. From Week 6, `POST` registers one metadata record and publishes `file.added`. |
| `/v1/peers` | Lists or registers peers. |
| `/v1/messages` | Reads messages accepted by the node. |
| `/v1/remote-files` | Requests file metadata from a registered peer using gRPC. |
| `/v1/events` | Week 6: recent events and event counters (`?kind=` filters). |
| `/v1/files/{name}` | Week 7: upload (`PUT`) or download (`GET`) file content when `-data` is set. |

Check Node A's health:

```bash
curl -i http://127.0.0.1:8081/healthz
```

List local file metadata:

```bash
curl -i http://127.0.0.1:8081/v1/files
```

Read the current status:

```bash
curl -i http://127.0.0.1:8081/v1/status
```

Update the status to degraded:

```bash
curl -i -X POST \
  http://127.0.0.1:8081/v1/status \
  -H 'Content-Type: application/json' \
  --data '{"status":"degraded"}'
```

The status endpoint accepts `healthy` and `degraded`. Invalid requests are rejected according to the API contract in `docs/api-and-protocols.md`.

## Peer registration and remote metadata

Run these commands from the `source/` directory while both nodes are running.

Register Node B with Node A:

```bash
curl -i -X POST \
  http://127.0.0.1:8081/v1/peers \
  -H 'Content-Type: application/json' \
  --data-binary @testdata/peer-b.json
```

A successful registration returns HTTP 201.

List registered peers:

```bash
curl -i http://127.0.0.1:8081/v1/peers
```

Request remote file metadata:

```bash
curl -i \
  'http://127.0.0.1:8081/v1/remote-files?peer_id=node-b'
```

When the peer is registered and its gRPC service is available, the remote metadata request returns HTTP 200. The recorded test data includes filenames such as `diagram.txt` and `notes.txt`.

Registering a duplicate peer returns HTTP 409 with a `duplicate_peer` error. If the remote gRPC service is unavailable, the request may return HTTP 503.

## TCP and UDP messaging

The project includes an IPC client for testing TCP and UDP communication. Run the following command from the `source/` directory while Node B is running.

Send a TCP message to Node B:

```bash
go run ./cmd/ipcclient \
  -network tcp \
  -target 127.0.0.1:8182 \
  -id node-a \
  -text "hello from node-a" \
  -request demo-tcp
```

For UDP, change `-network tcp` to `-network udp` and use a different request ID.

The client waits for an acknowledgement. Successful communication depends on the target node being available and reachable. UDP does not guarantee delivery or ordering.

Read messages accepted by Node B:

```bash
curl -i http://127.0.0.1:8082/v1/messages
```

The message inbox keeps a limited recent history in memory. Messages are not stored permanently.

## Events (Week 6)

Each node has one in-memory event bus with a bounded queue per subscriber. Two consumers, an audit logger and a counter, receive every event. Start two nodes that notify each other over the CW1 TCP transport:

```bash
cd source
go run ./cmd/node -id node-b -http 127.0.0.1:8082 -tcp 127.0.0.1:7002 -notify 127.0.0.1:7001
go run ./cmd/node -id node-a -http 127.0.0.1:8081 -tcp 127.0.0.1:7001 -notify 127.0.0.1:7002
```

Register a metadata record on node A and look at the events on both nodes:

```bash
curl -s -X POST http://127.0.0.1:8081/v1/files -H 'Content-Type: application/json' \
  --data '{"name":"notes.txt","size":22,"sha256":"11056dff69c8468787e89fffbd6fae9622d57995d0a2a92161206b274521a2bc","modified_unix":1764633600}'
curl -s http://127.0.0.1:8081/v1/events
curl -s http://127.0.0.1:8082/v1/events
```

Node A shows `file.added` and node B shows `peer.file.added` with the same ID and origin. Delivery policy: a full subscriber queue drops the new event for that subscriber only (counted as `queue_dropped`); a peer that does not answer is tried three times with a 2 s deadline each and then counted as `forward_dropped`. The bus is not durable and does not guarantee exactly-once delivery. `go run ./cmd/eventdemo` shows a slow subscriber next to two fast ones. The full contract is in `docs/api-and-protocols.md`.

Run the Week 6 checks from `source/`:

```bash
sh scripts/check-cw2.sh smoke
sh scripts/check-cw2.sh acceptance
sh scripts/check-cw2.sh race
```

## File storage (Week 7)

Start a node with its own data folder:

```bash
cd source
go run ./cmd/node -id node-a -http 127.0.0.1:8081 -grpc 127.0.0.1:9091 -data ../data-a -max-file-bytes 1048576
```

Upload with the expected size and SHA-256, then download and compare:

```bash
printf 'synthetic file\n' > hello.txt
curl -s -X PUT -H "X-Content-SHA256: $(sha256sum hello.txt | cut -c1-64)" \
  --data-binary @hello.txt http://127.0.0.1:8081/v1/files/hello.txt
curl -s http://127.0.0.1:8081/v1/files/hello.txt -o downloaded.txt
sha256sum hello.txt downloaded.txt
curl -s http://127.0.0.1:8081/v1/files
```

On macOS use `shasum -a 256` instead of `sha256sum`. A bad name returns 400, a file over the limit 413, and a digest that does not match the bytes 422; nothing is stored in those cases and no event is published. `-data` cannot be combined with `-seed`.

## Three nodes with Docker Compose (Week 8)

Requirements: Docker Desktop or Docker Engine with Compose v2, through the module's approved route. Run from the submission root (the folder with `compose.yaml` and `source/`), not from `source/`:

```bash
cp .env.example .env            # APP_PACKAGE=./cmd/node; GO_IMAGE pins the build image
docker compose config --quiet   # structural check
docker compose up --build -d
docker compose ps               # wait until all three are healthy
curl -s http://127.0.0.1:8081/healthz
curl -s http://127.0.0.1:8082/healthz
curl -s http://127.0.0.1:8083/healthz
curl -s 'http://127.0.0.1:8081/v1/remote-files?peer_id=node-b'
docker compose down             # keeps the volumes; down -v deletes them
```

Each node reports its own ID and registers its seed (`/v1/peers`). To check Docker plumbing first, run with `APP_PACKAGE=./cmd/deploycheck`; that probe is setup evidence only. `scripts/week08-compose-check.sh` runs the whole Week 8 check (probe, image tests, three nodes, a remote call, isolation, stop and restart, persistence) and writes `evidence/week08/compose-run.txt`. Configuration variables and rules are in `docs/api-and-protocols.md`; the layout is in `docs/deployment.md`.

## Secure deployment with TLS, JWT and mutual TLS (Week 9)

Use the standalone `compose.secure.yaml`; never merge it with `compose.yaml`. From the submission root:

```bash
docker compose down                                  # stop the cleartext stack first
(cd source && go run ./cmd/devcert -out ../secrets)  # new private folder; never committed
chmod 700 secrets
docker compose -f compose.secure.yaml config --quiet
docker compose -f compose.secure.yaml up --build -d
curl --cacert secrets/ca.crt https://localhost:8441/healthz
umask 077
(cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role reader -sub student -ttl 5m) > /tmp/tok
printf 'Authorization: Bearer %s\n' "$(cat /tmp/tok)" > /tmp/hdr   # header file: the token stays off the command line
curl --cacert secrets/ca.crt -H @/tmp/hdr https://localhost:8441/v1/peers
```

Do not paste token output into evidence or chat. `cmd/request` can also send it from a file: `go run ./cmd/request -url https://localhost:8441/v1/files -ca ../secrets/ca.crt -token-file /tmp/tok`. Reader tokens can read; writer tokens can also upload. `scripts/week09-security-check.sh` runs the whole secure check and writes `evidence/week09/compose-secure-run.txt`. Roles, routes and errors are in `docs/api-and-protocols.md` (Week 9); the threat model is `docs/threat-model.md`.

## Membership and synchronisation (Week 10)

With `compose.secure.yaml` the three nodes find each other from their seeds, announce themselves every second over mutual TLS, and copy each other's files. Using the token header file from the previous section:

```bash
curl --cacert secrets/ca.crt -H @/tmp/hdr https://localhost:8441/v1/membership   # live members and incarnation
curl --cacert secrets/ca.crt -H @/tmp/hdr https://localhost:8442/v1/sync         # versions, quarantine, counters
docker compose -f compose.secure.yaml stop node-a    # node-b and node-c continue
docker compose -f compose.secure.yaml start node-a   # returns with a new incarnation and catches up
```

`scripts/final-acceptance.sh` runs every Go check and the whole three-container scenario and writes `evidence/final/acceptance-run.txt`. Rules and formats are in `docs/api-and-protocols.md` (Week 10).

## Regenerating Protocol Buffers files

Regenerate the Go bindings only if the Protocol Buffers definitions have changed and the generated files need updating.

The generation script is located at `source/scripts/generate.sh`. It requires `protoc` and the relevant Go generators to be available as specified by the project.

From the repository root, run:

```bash
cd source
sh scripts/generate.sh
```

Review any generated changes and run the build and test commands afterwards. Regeneration is not necessary for normal application use.

## Troubleshooting

- **A port is already in use:** Check whether another node process is running and stop it before restarting.
- **A health request fails:** Confirm that the relevant node is running and that the correct HTTP port is being used.
- **Remote metadata returns HTTP 503:** Check that the peer is registered and its gRPC service is available.
- **Peer registration returns HTTP 409:** The peer may already be registered. Check the output of `GET /v1/peers`.
- **The generation script cannot find `protoc`:** Install the required Protocol Buffers compiler and ensure it is available on your `PATH`.
- **A test-data file cannot be found:** Check that the command is being run from the `source/` directory when it uses a relative path.

## Cleanup

To stop the nodes, press `Ctrl+C` in Terminal 1 and Terminal 2.

If a port remains occupied, check for a node process that has not stopped before starting the application again. Do not terminate unrelated processes.

## Safety and limitations

- The supplied node scripts bind services to loopback addresses for local testing. They are not configured for public deployment.
- TLS, JWT and mutual TLS are enforced only with `SECURITY_MODE=required` (`compose.secure.yaml`). The loopback scripts and `compose.yaml` (`insecure-lab`) are unauthenticated and for the closed lab only.
- Outside the Week 10 cluster profile, peer registration and metadata catalogues are held in memory. In the cluster profile, file content, versions, the incarnation and replay watermarks persist under `DATA_DIR`.
- The message inbox is held in memory and is cleared when the node stops.
- The CW1 `/v1/remote-files` call returns metadata only; content moves between nodes through the Week 10 verified transfer.
- Remote metadata requests depend on the selected peer and its gRPC service being available.
- Outside secure mode the gRPC `requester_id` does not prove the requester's identity; in secure mode it must equal the caller's certificate identity.
- UDP delivery is not guaranteed.
- This project is a coursework prototype and should not be treated as a production-ready file-sharing service.

## Further documentation

See the following files for more information:

- `docs/api-and-protocols.md` — API and protocol documentation.
- `docs/deployment.md` — Compose layouts (cleartext lab and secure).
- `docs/threat-model.md` — Week 9 assets, trust boundaries, roles and residual risks.
- `docs/cw2-architecture.png` (source `cw2-architecture.dot`) — CW2 node architecture.
- `docs/acceptance-matrix.md` — CW2-RT0 and CW2-AT1 to AT7 with evidence files.
- `report/` — the CW2 report.
- `docs/test-results.txt` — Recorded test results.
- `docs/architecture.png` — Architecture diagram.
- `evidence/week01/` to `evidence/week10/` and `evidence/final/` — Evidence records for the weekly checkpoints.
- `evidence/final-integration/` — Evidence for final integration.
- `implementation-log.md` — Implementation history and AI-use disclosure.
- `source/docs/week01-design-note.md` — Week 1 design note.
- `source/docs/week03-architecture.md` — Week 3 architecture documentation.
- `source/NOTICE_CW2.md`, `source/docs/cw2-integration.md`, `source/docs/evidence-record-cw2.md`, `source/scripts/check-cw2.sh` — Supplied CW2 teaching material (overlay notice, integration guide, evidence template, check script).
