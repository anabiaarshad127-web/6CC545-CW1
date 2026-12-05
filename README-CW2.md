# CW2: Decentralised Three-Node File Service

A Go-based distributed file service that stores files with verified integrity, publishes events and runs as three equal peers using Docker Compose.

In the secure profile:

- Clients use HTTPS with JWT roles.
- Nodes communicate over mutual TLS.
- Nodes discover each other from seeds and synchronise files, checking file size and SHA-256.
- Conflicts are resolved using a fixed version-based rule.
- There is no permanent coordinator after start-up.

The CW1 features (REST status, peer registry, TCP/UDP messages and gRPC metadata) remain part of the same node.

The commands below describe how to configure, build, test, start, verify and stop the submitted system. Recorded results are available in `evidence/`.

## 1. Prerequisites

| Software | Purpose | Version used for the evidence |
|---|---|---|
| Docker Engine or Docker Desktop with Compose v2 | Builds the image and runs the three nodes | Engine 29.9.3, Compose v5.7.1 |
| Go 1.25 or later (`source/go.mod` specifies Go 1.25.0) | Runs tests and the `devcert` and `devtoken` tools | go1.25.1 linux/amd64 |
| `curl` | Sends HTTP requests | curl 8 |
| `sha256sum` | Checks file integrity | coreutils |
| POSIX-compatible shell | Runs the scripts and commands | — |
| C compiler | Required for `go test -race` through cgo | GCC 13.3 |

Go dependencies, including `google.golang.org/grpc`, `google.golang.org/protobuf` and `github.com/golang-jwt/jwt/v5`, are pinned in `source/go.mod` and `source/go.sum`.

The generated Protocol Buffers files are committed. `protoc` is only required if `files.proto` is changed, using `source/scripts/generate.sh`.

Run commands from the submission root unless a step specifically says to use `source/`.

The command examples use `sha256sum`. On macOS, where this command may not be installed by default, use `shasum -a 256` in its place.

## 2. Configuration

Create the local environment file:

```bash
cp .env.example .env
```

The `.env` file contains build configuration, not secrets.

| Variable | Default | Purpose |
|---|---|---|
| `GO_IMAGE` | `golang:1.27.3-bookworm` | Go build image for the node and probe |
| `RUNTIME_IMAGE` | `debian:bookworm-slim` | Runtime image; the node runs as user 65532 with a read-only root filesystem |
| `APP_PACKAGE` | `./cmd/node` in the secure Compose configuration | Selects the application package to build |

The secure Compose configuration explicitly builds `./cmd/node`. The Dockerfile's default package for a direct build is `./cmd/deploycheck`, which is a deployment-check utility rather than the running node. Compose overrides that default.

If Docker Hub cannot be reached, set the image variables to available local images. The evidence was recorded using `cw2-local/go:1.25.1-noble` and `cw2-local/runtime:noble`. See `evidence/final/container-environment.md`.

The secure Compose profile configures each node through environment variables:

- Identity: `NODE_ID`.
- Listeners: `HTTP_ADDR` (client HTTPS), `GRPC_ADDR` (gRPC) and `PEER_HTTP_ADDR` (peer mutual TLS).
- Advertised addresses: `*_ADVERTISE`.
- Storage: `DATA_DIR=/data`, on a separate volume for each node.
- Seeds: `PEER_SEEDS`, configured as a ring: node-a → node-b → node-c → node-a.
- Trust and security: `PEER_ALLOWLIST`, `SECURITY_MODE=required`, certificate, key, CA and JWT key paths under `/run/secrets`, `JWT_ISSUER=cw2-lab` and `JWT_AUDIENCE=cw2-api`.

The complete configuration is documented in `docs/api-and-protocols.md`.

## 3. Ports and network layout

| Node | Client HTTPS host port | Internal gRPC port | Internal peer HTTPS port |
|---|---:|---:|---:|
| node-a | `127.0.0.1:8441` | 9443 | 9444 |
| node-b | `127.0.0.1:8442` | 9443 | 9444 |
| node-c | `127.0.0.1:8443` | 9443 | 9444 |

The client HTTPS ports are published on the host. The gRPC and peer HTTPS ports are available only on the Docker Compose network; they are not published as host ports.

Each node has its own container identity, certificate and persistent volume.

## 4. Certificate and token setup

### 4.1 Generate local certificates

Generate a new lab CA, three node certificates and a JWT key:

```bash
(cd source && go run ./cmd/devcert -out ../secrets)
chmod 700 secrets
```

The `devcert` tool refuses to overwrite an existing output folder. The generated `secrets/` folder is ignored by Git and Docker and must not be included in the submission archive.

These are development certificates for the lab, not certificates from a managed production PKI.

### 4.2 Generate reader and writer tokens

Create a private temporary folder and issue short-lived tokens:

```bash
umask 077
TOK=$(mktemp -d)

for r in reader writer; do
  (cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role "$r" -sub student -ttl 15m) > "$TOK/$r"
  printf 'Authorization: Bearer %s\n' "$(cat "$TOK/$r")" > "$TOK/h$r"
done
```

The roles are:

- `reader`: can read files and permitted read-only endpoints.
- `writer`: can read and upload files.

Tokens last for up to 15 minutes. Generate new tokens when they expire. Do not print, commit or include tokens in the submission archive.

## 5. Build the secure Docker image

Validate the Compose configuration and build the image:

```bash
docker compose -f compose.secure.yaml config --quiet && echo valid
docker compose -f compose.secure.yaml build
```

Expected configuration output:

```text
valid
```

The Dockerfile uses a multi-stage build. It also provides optional test targets:

```bash
docker build --target test .
docker build --target acceptance .
```

The `test` target runs `go test -race ./...`. The `acceptance` target runs the tests with `-tags acceptance`.

These direct `docker build` commands do not read `.env`. If local images are required, provide the appropriate `--build-arg GO_IMAGE=...` and runtime image build argument.

## 6. Start the three nodes

The cleartext lab stack must not run at the same time as the secure stack.

Start the secure deployment:

```bash
docker compose down
docker compose -f compose.secure.yaml up -d
docker compose -f compose.secure.yaml ps
```

Wait until all three nodes show `healthy` (approximately 10 seconds).

The containers have separate names, certificates and volumes:

- `cw2-secure_data-a`
- `cw2-secure_data-b`
- `cw2-secure_data-c`

## 7. Check node health

Run:

```bash
for p in 8441 8442 8443; do
  curl -s --cacert secrets/ca.crt "https://localhost:$p/healthz"
  echo
done
```

Expected results are one successful response per node:

```json
{"node_id":"node-a","status":"ok"}
{"node_id":"node-b","status":"ok"}
{"node_id":"node-c","status":"ok"}
```

`/healthz` is the only public route that does not require a token. The Compose health check runs `/app/probe -ca` inside each container.

## 8. Test authorised and rejected requests

Create a small test file and calculate its SHA-256:

```bash
printf 'hello from the README\n' > /tmp/readme.txt
H=$(sha256sum /tmp/readme.txt | cut -c1-64)
```

Upload the file using a writer token. An initial upload should return HTTP 201; replacing an existing file may return HTTP 200.

```bash
curl -s -w ' HTTP %{http_code}\n' \
  --cacert secrets/ca.crt \
  -H @"$TOK/hwriter" \
  -X PUT \
  -H "X-Content-SHA256: $H" \
  --data-binary @/tmp/readme.txt \
  https://localhost:8441/v1/files/readme.txt
```

Download and list files using a reader token:

```bash
curl -s --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  https://localhost:8441/v1/files/readme.txt

curl -s --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  https://localhost:8441/v1/files
echo
```

The following requests demonstrate rejected access:

| Test | Expected result |
|---|---|
| Request without a token | HTTP 401 |
| Reader attempts an upload | HTTP 403 |
| Upload with an incorrect digest | HTTP 422 |
| Plaintext request to the HTTPS port | HTTP 400 |
| HTTPS request without the lab CA | curl exit code 60 |

Run the negative checks:

```bash
# No token: expected HTTP 401
curl -s -o /dev/null -w '%{http_code}\n' \
  --cacert secrets/ca.crt \
  https://localhost:8441/v1/files

# Reader upload: expected HTTP 403
curl -s -o /dev/null -w '%{http_code}\n' \
  --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  -X PUT \
  -H "X-Content-SHA256: $H" \
  --data-binary @/tmp/readme.txt \
  https://localhost:8441/v1/files/x.txt

# Wrong digest: expected HTTP 422
curl -s -o /dev/null -w '%{http_code}\n' \
  --cacert secrets/ca.crt \
  -H @"$TOK/hwriter" \
  -X PUT \
  -H "X-Content-SHA256: $(printf other | sha256sum | cut -c1-64)" \
  --data-binary @/tmp/readme.txt \
  https://localhost:8441/v1/files/y.txt

# Plaintext request: expected HTTP 400
curl -s -o /dev/null -w '%{http_code}\n' \
  http://localhost:8441/healthz

# Request without the lab CA: expected certificate verification failure
curl -s https://localhost:8441/healthz
echo "curl exit $?"
```

## 9. Check peer communication and diagnostics

Check membership and peer information:

```bash
# Live members, incarnations and expiry counters
curl -s --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  https://localhost:8441/v1/membership
echo

# Peers by service name
curl -s --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  https://localhost:8442/v1/peers
echo

# Node-c requests node-a's remote-file metadata
curl -s --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  'https://localhost:8443/v1/remote-files?peer_id=node-a'
echo

# Check peer file events on node-b
curl -s --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  'https://localhost:8442/v1/events?kind=peer.file.added'
echo
```

Every node should list the other two. Each node announces itself every second. A member that is silent for 4 seconds expires.

A diagnostic snapshot reports known and available peers, stored files, published and dropped events, and fetched and failed transfers:

```bash
curl -s --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  https://localhost:8442/v1/diagnostics
echo
```

Structured logs can be inspected with:

```bash
docker compose -f compose.secure.yaml logs
```

The logs record events, drops, joins, expiry, rejected replay and failed transfers. The complete field list is in `docs/api-and-protocols.md`, under "Diagnostic snapshot".

## 10. Transfer a file and verify its integrity

Generate a 1 MiB random file and calculate its SHA-256:

```bash
head -c 1048576 /dev/urandom > /tmp/big.bin
H=$(sha256sum /tmp/big.bin | cut -c1-64)
echo "source   $H"
```

Upload it to node-a only:

```bash
curl -s -o /dev/null -w 'PUT %{http_code}\n' \
  --cacert secrets/ca.crt \
  -H @"$TOK/hwriter" \
  -X PUT \
  -H "X-Content-SHA256: $H" \
  --data-binary @/tmp/big.bin \
  https://localhost:8441/v1/files/big.bin
```

Allow time for synchronisation, then download it from each node:

```bash
sleep 10

for p in 8441 8442 8443; do
  curl -s --cacert secrets/ca.crt \
    -H @"$TOK/hreader" \
    "https://localhost:$p/v1/files/big.bin" \
    -o /tmp/got.bin

  echo "port $p  $(wc -c < /tmp/got.bin) bytes  $(sha256sum /tmp/got.bin | cut -c1-64)"
done
```

Check the files stored inside the containers:

```bash
for n in node-a node-b node-c; do
  docker compose -f compose.secure.yaml exec -T "$n" sha256sum /data/files/big.bin
done
```

Check the version and writer information:

```bash
curl -s --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  https://localhost:8443/v1/sync
echo
```

Expected result: all three downloads and all three files on disk should have a size of 1,048,576 bytes and the same SHA-256 as the source file.

Node-b and node-c fetch the file from node-a over the mutual-TLS peer listener. They obtain the expected size and digest from node-a's authenticated catalogue and commit the file only after both checks succeed.

## 11. Conflict resolution and recovery

The conflict policy has three rules:

1. The higher logical version wins.
2. With equal versions, the larger writer ID wins.
3. The same writer and version with different content is quarantined.

Run the conflict test:

```bash
bash scripts/week10-conflict-check.sh
```

This tests version 5 on node-b and node-c in both arrival orders.

To test failure and recovery, stop node-a:

```bash
docker compose -f compose.secure.yaml stop node-a
sleep 6

curl -s --cacert secrets/ca.crt \
  -H @"$TOK/hreader" \
  https://localhost:8442/v1/membership
echo
```

Node-b and node-c should continue working and expire node-a.

Restart node-a:

```bash
docker compose -f compose.secure.yaml start node-a
```

Node-a should return with a higher incarnation and rejoin the cluster. File recovery and synchronisation should be checked using the transfer and acceptance tests described above.

## 12. Run the Go tests

Run these commands from the submission root:

```bash
cd source

go mod verify
go build ./...

# CW1 regression and CW2 unit/integration tests
go test ./... -count=1 -timeout 60s

# CW2 acceptance tests
go test -tags acceptance ./... -count=1 -timeout 60s

# Race tests
go test -race ./... -count=1 -timeout 120s
go test -race -tags acceptance ./... -count=1 -timeout 120s

# Static analysis and formatting
go vet ./...
gofmt -l .

# Event demonstration
go run ./cmd/eventdemo

cd ..
```

Expected results:

- Build completes without errors.
- Test packages report `ok`.
- `go vet ./...` produces no findings.
- `gofmt -l .` prints no filenames when all Go files are formatted.
- `go mod verify` reports `all modules verified`.
- The event demonstration shows the subscriber and drop counts.

## 13. Run the full integration checks

The complete assessed scenario is scripted. Run the scripts from the submission root in a clean working copy of the repository.

The scripts may create credentials and overwrite evidence transcripts, so back up any evidence you need to retain before running them.

**Important — final acceptance script:** `scripts/final-acceptance.sh` refuses to run if `secrets/` already exists. It creates fresh credentials in `secrets/` and overwrites `evidence/final/acceptance-run.txt`. It also runs `docker compose down -v`, which deletes the existing `cw2-secure` Docker volumes and their stored data. Back up anything you need before running it, and run it only if you accept these effects.

The scripts and their transcript locations are:

```bash
bash scripts/week08-compose-check.sh > evidence/week08/compose-run.txt 2>&1
```

```bash
bash scripts/week09-security-check.sh > evidence/week09/compose-secure-run.txt 2>&1
```

```bash
bash scripts/final-acceptance.sh
```

The final acceptance script runs the Go checks and then starts the three secure containers from empty volumes. It checks:

- Peer discovery.
- Authorised and rejected requests.
- The 1 MiB transfer through the API and on disk.
- Concurrent writes.
- Stopping, restarting and recovering a node.
- Log searches for credentials.
- Clean shutdown.
- Conflict resolution through the Week 10 conflict script.

The final integration run takes approximately four minutes.

The evidence transcripts are stored under `evidence/`. The final recorded acceptance environment is documented in `evidence/final/container-environment.md`.

## 14. Stop the nodes and clean up

Stop the containers gracefully:

```bash
docker compose -f compose.secure.yaml stop
```

Expected result: the nodes log `stopped cleanly`.

Remove the containers and network while keeping the stored files:

```bash
docker compose -f compose.secure.yaml down
```

To remove the volumes as well, use:

```bash
docker compose -f compose.secure.yaml down -v
```

**Warning:** `down -v` deletes the three node volumes and all files stored in them. Use it only when you intend to remove the stored data.

Remove the generated credentials and temporary test files when they are no longer needed:

```bash
rm -rf secrets
rm -rf "$TOK"
rm -f /tmp/readme.txt /tmp/big.bin /tmp/got.bin
```

Do not include generated certificates, private keys, JWT keys or tokens in the submission archive.

## 15. Known limitations

- The JWT key is shared and uses HS256, as required by the supplied contract. Any node, or anyone who obtains `jwt.key`, can mint a writer token. There is no token revocation or rate limit on failed logins.
- Certificates are generated by the lab tool `devcert` (CA validity 7 days, node certificate validity 48 hours). They are not issued by a managed PKI.
- Synchronisation is eventual, not consensus. The conflict rule keeps one version and may discard a concurrent edit. Deletions are not replicated.
- Membership uses a full list, which is suitable for a three-node lab. A larger cluster would need gossip with partial views. A partitioned node appears the same as a stopped node.
- Events are held in memory and delivered at most once per subscriber. The five-second anti-entropy round repairs missed events.
- Version metadata is exchanged as JSON on the peer listener rather than through an extension to the committed gRPC schema.
- `compose.yaml` and the `source/scripts/run-node-*.sh` scripts are unauthenticated closed-lab profiles from Weeks 1 to 8. Use them only on loopback or a private network.
- The evidence was recorded using locally built base images and Go 1.25.1. `staticcheck` could not be installed because the Go module proxy was blocked. `go vet` and `gofmt` were used for static checks.
- The nodes were tested on one host. The evidence does not demonstrate deployment across separate machines or behaviour under real network loss.

## 16. Other ways to run the node

### Cleartext lab profile (Week 8)

Start the three-node cleartext Compose profile:

```bash
docker compose up --build -d
```

Check node-a:

```bash
curl -s http://127.0.0.1:8081/healthz
```

The other nodes use ports 8082 and 8083.

Stop the profile:

```bash
docker compose down
```

This profile has no authentication. Its volumes are named `cw2-lab_data-*`.

### CW1 two-node local run

Run the two node scripts in separate terminals:

```bash
sh source/scripts/run-node-a.sh
```

```bash
sh source/scripts/run-node-b.sh
```

The status, peer, TCP/UDP message and gRPC metadata routes are documented in `docs/api-and-protocols.md` (Weeks 2 to 5).

## 17. Evidence and project documents

| Path | Contents |
|---|---|
| `cw2-report.pdf` | CW2 technical report |
| `evidence/week06/` to `evidence/week10/` | Weekly evidence records and supporting test transcripts |
| `evidence/final/` | Final acceptance transcript, toolchain record and final evidence record |
| `evidence/final-integration/` | Final integration evidence record |
| `evidence/screenshots/` | Screenshots supporting the recorded evidence |
| `docs/acceptance-matrix.md` | CW2 requirements and acceptance-test evidence locations |
| `docs/cw2-architecture.png` | CW2 architecture diagram |
| `docs/deployment.md` | Deployment documentation |
| `docs/api-and-protocols.md` | Routes, messages, configuration, roles and errors |
| `docs/CW2-api-and-protocols.md` | Additional CW2 API and protocol documentation |
| `docs/threat-model.md` | Assets, trust boundaries, threats, controls and residual risks |
| `docs/test-results.txt` | Recorded test results |
| `docs/CW2-test-results.txt` | Additional CW2 test results |
| `docs/architecture.png` | Retained CW1 architecture diagram |
| `evidence/week01/` to `evidence/week05/` | Retained CW1 weekly evidence |
| `source/NOTICE.md` and `source/NOTICE_CW2.md` | Notices and supplied material |
| `source/go.mod` and `source/go.sum` | Go module and dependency records |
| `repository.txt` | Original CW1 repository record |
| `repository-CW2.txt` | CW2 private repository URL, final tag and verified final commit |

The CW2 repository URL, immutable `final-cw2` tag and verified final commit must be recorded in `repository-CW2.txt` after the final commit and tag have been created and checked. Grant the teaching team access to the private repository before the submission deadline and viva.