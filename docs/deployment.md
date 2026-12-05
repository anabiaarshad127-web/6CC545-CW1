# Deployment

## Week 8 — Three nodes in Docker Compose (closed lab, cleartext)

```
 Host (only 127.0.0.1 is published); everything inside the box is on the bridge network "peers"
 ┌──────────────────────────────────────────────────────────────┐
 │  127.0.0.1:8081        127.0.0.1:8082        127.0.0.1:8083  │
 │       │                     │                     │          │
 │       │                     │                     │          │
 │       ▼                     ▼                     ▼          │
 │  ┌────────────┐  gRPC  ┌────────────┐  gRPC  ┌────────────┐  │
 │  │ node-a     │ ─────► │ node-b     │ ─────► │ node-c     │  │
 │  │ HTTP :8080 │        │ HTTP :8080 │        │ HTTP :8080 │  │
 │  │ gRPC :9090 │        │ gRPC :9090 │        │ gRPC :9090 │  │
 │  │ uid 65532  │        │ uid 65532  │        │ uid 65532  │  │
 │  └─────┬──────┘        └─────┬──────┘        └─────┬──────┘  │
 │        │  ◄── seed of node-c ┼─────────────────────┘         │
 │        ▼                     ▼                     ▼         │
 │  volume data-a         volume data-b         volume data-c   │
 │  at /data              at /data              at /data        │
 └──────────────────────────────────────────────────────────────┘
```

One image runs all three nodes. Everything that differs is set in `compose.yaml` as environment variables:

| Setting | node-a | node-b | node-c |
|---|---|---|---|
| `NODE_ID` | `node-a` | `node-b` | `node-c` |
| `HTTP_ADDR` / `GRPC_ADDR` (listen) | `0.0.0.0:8080` / `0.0.0.0:9090` | same | same |
| `HTTP_ADVERTISE` / `GRPC_ADVERTISE` | `http://node-a:8080` / `node-a:9090` | `node-b` … | `node-c` … |
| `DATA_DIR` | `/data` on `data-a` | `/data` on `data-b` | `/data` on `data-c` |
| `PEER_SEEDS` | `node-b:9090` | `node-c:9090` | `node-a:9090` |
| Host port | 127.0.0.1:8081 | 127.0.0.1:8082 | 127.0.0.1:8083 |

Each container has its own network namespace, so all three can use port 8080 inside. From the host a node is reached through its published port; from another container it is reached by service name and internal port. `localhost` inside a container is that container only. Only HTTP is published, on host loopback; gRPC stays on the private bridge.

### Image

The supplied multi-stage `Dockerfile` builds `APP_PACKAGE` (default in `compose.yaml` and `.env.example`: `./cmd/node`) and `./cmd/probe` with cgo disabled. The runtime image is `debian:bookworm-slim`, runs as user 65532 with a read-only root file system, a `/tmp` tmpfs and a writable `/data` owned by that user. The `test` target runs the ordinary tests with the race detector and the `acceptance` target also runs the feature tests; both use the cgo-enabled build stage. `./cmd/deploycheck` is the supplied plumbing probe: its health response says `assessment_ready: false` and it is not the assessed node.

### Data lifetime

| Command | Data |
|---|---|
| `docker compose stop` / `start` / `restart` | Kept; `Recover` rebuilds the index. |
| `docker compose down` then `up` | Kept: named volumes survive `down`. |
| `docker compose down -v` | Deleted. A deliberate, destructive reset, not part of the normal workflow. |

### Health

The health check runs `/app/probe -url http://127.0.0.1:8080/healthz`. It proves local readiness only (storage recovered, HTTP listening), not that authentication, transfer or peer synchronisation work, and not that the cluster has converged.

### Week 8 risk

This profile is cleartext and unauthenticated, limited to the private bridge and host loopback. Week 9 adds the separate `compose.secure.yaml`; the two files must not be combined.

## Week 9 — Secure profile (`compose.secure.yaml`)

```
 host 127.0.0.1                       Compose bridge "peers" (private)
 ---------------------                -----------------------------------------------------
 :8441 --TLS--> node-a :8443 API      node-a :9443 gRPC  <--mTLS-->  node-b :9443 gRPC
 :8442 --TLS--> node-b :8443 API      node-a :9444 peer  <--mTLS-->  node-b :9444 peer
 :8443 --TLS--> node-c :8443 API      (node-c the same; 9443/9444 never published)

 secrets/ (host, 0700)  ->  /run/secrets/{ca.crt, jwt.key, server.crt, server.key} per service
 secrets/ca.key stays on the host and is never mounted
```

- Standalone file: start it with `docker compose -f compose.secure.yaml up --build -d` after `docker compose down`. It uses project name `cw2-secure`, its own volumes and the ports 8441 to 8443 on 127.0.0.1.
- Each service gets only its own certificate and key, the CA certificate and the JWT key, as read-only Docker secrets. Local-file secrets are not encrypted; the private host folder is the protection.
- `SECURITY_MODE: required` and `PEER_ALLOWLIST: node-a,node-b,node-c` are set for every node. Seeds are the peer URLs (`https://node-b:9444`), in a ring.
- The health check runs `/app/probe -url https://localhost:8443/healthz -ca /run/secrets/ca.crt`. The node certificates carry `localhost` as a DNS SAN for this reason.
- Rotation: create a new `devcert` folder (it refuses to overwrite), point the secrets at it, `down` and `up`. Certificates expire after 48 hours.
