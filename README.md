# CW2: decentralised three-node file service (Distributed Applications)

A Go node that stores files with verified integrity, publishes events, and runs as three equal peers in Docker Compose. In the secure profile:
- clients use HTTPS with JWT roles;
- nodes talk to each other over mutual TLS;
- nodes discover each other from seeds and copy each other's files, checked by size and SHA-256;
- conflicts are settled by a fixed rule.

After start-up there is no coordinator. The CW1 features (REST status, peer registry, TCP/UDP messages, gRPC metadata) are still part of the same node.

Every command below was run on the submitted code. Results are in `evidence/` (see "Evidence and documents" at the end).

## 1. Required software

| Software | Why | Version used for the evidence |
|---|---|---|
| Docker Engine or Docker Desktop with Compose v2 | builds the image and runs the three nodes | Engine 29.9.3, Compose v5.7.1 |
| Go 1.25 or later (`source/go.mod` says `go 1.25.0`) | runs the tests and the two lab tools `devcert` and `devtoken` on the host | go1.25.1 linux/amd64 |
| `curl`, `sha256sum` (macOS: `shasum -a 256`), a POSIX shell | requests and checks | curl 8, coreutils |
| C compiler (only for `go test -race`) | the race detector needs cgo | gcc 13.3 |

Go dependencies (`google.golang.org/grpc`, `google.golang.org/protobuf`, `github.com/golang-jwt/jwt/v5`) are pinned in `source/go.mod` and `source/go.sum` and are downloaded by Go. The generated Protocol Buffers files are committed, so `protoc` is needed only to change `files.proto` (`source/scripts/generate.sh`).

Run every command from the submission root (the folder that holds `compose.secure.yaml` and `source/`) unless a step says otherwise.

## 2. Configuration

```bash
cp .env.example .env
```

`.env` holds no secrets. It sets the build images and the program to build:

| Variable | Default | Meaning |
|---|---|---|
| `GO_IMAGE` | `golang:1.27.3-bookworm` | build stage (compiles `cmd/node` and `cmd/probe`, runs the image test target) |
| `RUNTIME_IMAGE` | `debian:bookworm-slim` | runtime stage; the node runs as user 65532 on a read-only root filesystem |
| `APP_PACKAGE` | `./cmd/node` | the real node (`./cmd/deploycheck` only checks Docker plumbing) |

If Docker Hub cannot be reached, point the two image variables at local images. The evidence was recorded that way, with `cw2-local/go:1.25.1-noble` and `cw2-local/runtime:noble` (see `evidence/final/container-environment.md`).

Each node is configured only from outside, through the environment in `compose.secure.yaml`:
- identity: `NODE_ID`;
- listeners: `HTTP_ADDR` (client HTTPS 8443), `GRPC_ADDR` (9443), `PEER_HTTP_ADDR` (peer mutual TLS 9444);
- advertised addresses: `*_ADVERTISE`;
- storage: `DATA_DIR=/data` on its own volume;
- seeds: `PEER_SEEDS`, a ring a→b→c→a;
- trust: `PEER_ALLOWLIST`, `SECURITY_MODE=required`, the certificate, key, CA and JWT key paths under `/run/secrets`, `JWT_ISSUER=cw2-lab` and `JWT_AUDIENCE=cw2-api`.

Host ports: node-a `127.0.0.1:8441`, node-b `8442`, node-c `8443`. The peer and gRPC ports are reachable only on the Compose network. `docs/api-and-protocols.md` lists every variable.

## 3. Certificates and tokens

Create a new lab CA, three node certificates and a JWT key. `devcert` refuses to overwrite an existing folder, and `secrets/` is ignored by Git and Docker:

```bash
(cd source && go run ./cmd/devcert -out ../secrets)
chmod 700 secrets
```

Issue short-lived tokens into a private temporary folder. Never print or paste them:

```bash
umask 077
TOK=$(mktemp -d)
for r in reader writer; do
  (cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role $r -sub student -ttl 15m) > "$TOK/$r"
  printf 'Authorization: Bearer %s\n' "$(cat "$TOK/$r")" > "$TOK/h$r"
done
```

`reader` may read. `writer` may read and upload. A token lasts at most 15 minutes; run the loop again when it expires.

## 4. Build the image

```bash
docker compose -f compose.secure.yaml config --quiet && echo valid
docker compose -f compose.secure.yaml build
```

The `Dockerfile` is multi-stage. Two optional targets run the tests inside the build image:
- `docker build --target test .` runs `go test -race ./...`;
- `--target acceptance` runs it with `-tags acceptance`.

`docker build` does not read `.env`. With local images, add `--build-arg GO_IMAGE=<your Go image>` to these two commands.

## 5. Start the three nodes

```bash
docker compose down                                   # the cleartext lab stack must not run at the same time
docker compose -f compose.secure.yaml up -d
docker compose -f compose.secure.yaml ps              # wait until all three show "healthy" (about 10 s)
```

Each container has its own name on the network, its own volume (`cw2-secure_data-a`, `-b`, `-c`) and its own certificate.

## 6. Check node health

```bash
for p in 8441 8442 8443; do curl -s --cacert secrets/ca.crt https://localhost:$p/healthz; echo; done
```

Expected: `{"node_id":"node-a","status":"ok"}`, then node-b and node-c. `/healthz` is the only route that needs no token. The Compose health check runs `/app/probe -ca` inside each container.

## 7. Authorised and rejected requests

```bash
printf 'hello from the README\n' > /tmp/readme.txt
H=$(sha256sum /tmp/readme.txt | cut -c1-64)
# writer upload -> 201 (200 if the file already existed)
curl -s -w ' HTTP %{http_code}\n' --cacert secrets/ca.crt -H @"$TOK/hwriter" -X PUT \
  -H "X-Content-SHA256: $H" --data-binary @/tmp/readme.txt https://localhost:8441/v1/files/readme.txt
# reader download and list -> 200
curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" https://localhost:8441/v1/files/readme.txt
curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" https://localhost:8441/v1/files; echo
# rejected: no token -> 401, reader upload -> 403, wrong digest -> 422, plaintext -> 400, no lab CA -> curl exit 60
curl -s -o /dev/null -w '%{http_code}\n' --cacert secrets/ca.crt https://localhost:8441/v1/files
curl -s -o /dev/null -w '%{http_code}\n' --cacert secrets/ca.crt -H @"$TOK/hreader" -X PUT \
  -H "X-Content-SHA256: $H" --data-binary @/tmp/readme.txt https://localhost:8441/v1/files/x.txt
curl -s -o /dev/null -w '%{http_code}\n' --cacert secrets/ca.crt -H @"$TOK/hwriter" -X PUT \
  -H "X-Content-SHA256: $(printf other | sha256sum | cut -c1-64)" --data-binary @/tmp/readme.txt https://localhost:8441/v1/files/y.txt
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:8441/healthz
curl -s https://localhost:8441/healthz; echo "curl exit $?"
```

## 8. Peer communication

```bash
# live members, incarnations and expiry counters
curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" https://localhost:8441/v1/membership; echo
# peers by service name
curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" https://localhost:8442/v1/peers; echo
# node-c asks node-a over gRPC with mutual TLS
curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" 'https://localhost:8443/v1/remote-files?peer_id=node-a'; echo
# node-a's upload arrived as a peer event
curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" 'https://localhost:8442/v1/events?kind=peer.file.added'; echo
```

Every node lists the other two. Each node announces itself every second, and a member that is silent for 4 s expires.

One diagnostic snapshot per node shows the known peers and their availability, stored files, published and dropped events, and fetched and failed transfers (field list in `docs/api-and-protocols.md`, "Diagnostic snapshot"). The structured logs (`docker compose -f compose.secure.yaml logs`) record every event, drop, join, expiry, rejected replay and failed transfer:

```bash
curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" https://localhost:8442/v1/diagnostics; echo
```

## 9. Transfer a file and verify it

Upload 1 MiB of random bytes to node-a only. After a few seconds, every node holds the same bytes:

```bash
head -c 1048576 /dev/urandom > /tmp/big.bin
H=$(sha256sum /tmp/big.bin | cut -c1-64); echo "source   $H"
curl -s -o /dev/null -w 'PUT %{http_code}\n' --cacert secrets/ca.crt -H @"$TOK/hwriter" -X PUT \
  -H "X-Content-SHA256: $H" --data-binary @/tmp/big.bin https://localhost:8441/v1/files/big.bin
sleep 10
for p in 8441 8442 8443; do
  curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" https://localhost:$p/v1/files/big.bin -o /tmp/got.bin
  echo "port $p  $(wc -c < /tmp/got.bin) bytes  $(sha256sum /tmp/got.bin | cut -c1-64)"
done
for n in node-a node-b node-c; do docker compose -f compose.secure.yaml exec -T $n sha256sum /data/files/big.bin; done
curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" https://localhost:8443/v1/sync; echo   # version and writer per file
```

The three downloads and the three files on disk must show 1,048,576 bytes and the source digest. node-b and node-c fetched the file from node-a over the mutual-TLS peer listener. They took the expected size and digest from node-a's authenticated catalogue and committed the file only after both matched.

Conflicts follow three rules:
1. The higher logical version wins.
2. With equal versions, the larger writer ID wins.
3. The same writer and version with different content is quarantined.

`bash scripts/week10-conflict-check.sh` demonstrates this with version 5 on node-b and node-c in both arrival orders.

Failure and recovery:

```bash
docker compose -f compose.secure.yaml stop node-a      # node-b and node-c expire node-a and keep working
sleep 6; curl -s --cacert secrets/ca.crt -H @"$TOK/hreader" https://localhost:8442/v1/membership; echo
docker compose -f compose.secure.yaml start node-a     # returns with a higher incarnation and catches up
```

## 10. Run the tests

From `source/`:

```bash
cd source
go mod verify
go build ./...
go test ./... -count=1 -timeout 60s                          # CW1 regression and CW2 unit/integration tests
go test -tags acceptance ./... -count=1 -timeout 60s          # adds the supplied CW2 acceptance tests
go test -race ./... -count=1 -timeout 120s
go test -race -tags acceptance ./... -count=1 -timeout 120s
go vet ./... && gofmt -l .                                    # gofmt prints nothing when every file is formatted
go run ./cmd/eventdemo                                        # two fast subscribers and one slow one
cd ..
```

The whole assessed scenario is scripted. Run the scripts in a clone of the repository, so that each transcript records the commit it tested. Each script refuses to run if `secrets/` already exists, and creates and uses its own tokens:

```bash
docker compose -f compose.secure.yaml down; rm -rf secrets   # the scripts create their own secrets
bash scripts/week08-compose-check.sh    > evidence/week08/compose-run.txt 2>&1
bash scripts/week09-security-check.sh   > evidence/week09/compose-secure-run.txt 2>&1; rm -rf secrets
bash scripts/final-acceptance.sh        > evidence/final/acceptance-run.txt 2>&1; rm -rf secrets
```

`final-acceptance.sh` runs every Go check, then the three secure containers from empty volumes:
- discovery;
- authorised and rejected calls;
- the 1 MiB transfer checked through the API and on disk;
- concurrent writes;
- stopping, restarting and recovering a node;
- the log search for credentials;
- clean shutdown;
- then the conflict script.

It takes about four minutes.

## 11. Stop and clean up

```bash
docker compose -f compose.secure.yaml stop     # SIGTERM; each node logs "stopped cleanly" in about 1 s
docker compose -f compose.secure.yaml down     # removes containers and network, keeps the volumes
docker compose -f compose.secure.yaml down -v  # also deletes the three volumes (all stored files)
rm -rf secrets "$TOK" /tmp/readme.txt /tmp/big.bin /tmp/got.bin
```

## 12. Known limitations

- The JWT key is shared (HS256, fixed by the supplied contract). Any node, or anyone who reads `jwt.key`, can mint a writer token. There is no revocation and no rate limit on failed logins.
- Certificates come from the lab tool `devcert` (CA 7 days, nodes 48 hours), not a managed PKI.
- Synchronisation is eventual, not consensus. The conflict rule keeps one version and can discard a concurrent edit. Deletes are not replicated.
- Membership is a full list, which suits a three-node lab but would need gossip with partial views at scale. A partitioned node looks the same as a stopped one.
- Events are in memory and at most once per subscriber; the five-second anti-entropy round repairs a missed event.
- Version metadata is exchanged as JSON on the peer listener, because `protoc` was not available to regenerate the gRPC code.
- `compose.yaml` and the `source/scripts/run-node-*.sh` scripts are the unauthenticated closed-lab profiles from Weeks 1 to 8. Use them only on loopback or a private network.
- The evidence was recorded with locally built base images and Go 1.25.1. `staticcheck` could not be installed (Go module proxy blocked), so `go vet` and `gofmt` were the static checks.

## Other ways to run the node

- **Cleartext lab profile (Week 8):** `docker compose up --build -d`, then `curl -s http://127.0.0.1:8081/healthz` (8082, 8083 for the other nodes), then `docker compose down`. No authentication; volumes `cw2-lab_data-*`.
- **CW1 two-node local run:** `sh source/scripts/run-node-a.sh` and `sh source/scripts/run-node-b.sh` in two terminals. The status, peers, TCP/UDP messages and gRPC metadata routes are described in `docs/api-and-protocols.md` (Weeks 2 to 5).

## Evidence and documents

| Path | Contents |
|---|---|
| `report/cw2-report.pdf` (`.docx`, `.md`) | technical report |
| `implementation-log.md` | dated log of work, problems, tests, feedback and AI use |
| `evidence/week06/` … `evidence/week10/` | weekly evidence records and transcripts for each checkpoint tag |
| `evidence/final/` | final acceptance transcript, toolchain record, final evidence record |
| `evidence/screenshots/` | excerpts of the transcripts as images |
| `docs/acceptance-matrix.md` | CW2-RT0 and CW2-AT1 to AT7, each with its evidence location |
| `docs/cw2-architecture.png` (`.dot`), `docs/deployment.md` | architecture and Compose deployment |
| `docs/api-and-protocols.md` | routes, messages, configuration, roles and errors |
| `docs/threat-model.md` | assets, trust boundaries, threats, controls, residual risks |
| `docs/test-results.txt` | recorded test results |
| `repository.txt` | private repository and final tag |
| `evidence/week01/` … `evidence/week05/`, `evidence/final-integration/`, `evidence-record.md`, `docs/architecture.png`, `source/docs/` | CW1 records, kept as submitted |
| `source/NOTICE.md`, `source/NOTICE_CW2.md`, `source/DEPENDENCIES*.md` | supplied material and third-party dependencies |
