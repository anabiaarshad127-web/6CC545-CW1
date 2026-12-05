# Threat model (Week 9, Task 9.1)

This covers the secure profile (`SECURITY_MODE=required`, `compose.secure.yaml`). The cleartext profiles (loopback CW1 mode and the Week 8 `insecure-lab` Compose file) have no authentication and are for the closed lab only.

## Assets

| Asset | Where it lives | Why it matters |
|---|---|---|
| Stored files and their SHA-256 | each node's `DATA_DIR/files` volume | Integrity and confidentiality of user data. |
| Catalogue and events | node memory, rebuilt from storage | Wrong metadata leads peers to fetch or trust the wrong content. |
| Node private keys | `secrets/node-*/server.key`, mounted read-only per service | Whoever holds one can act as that node. |
| CA private key | `secrets/ca.key`, host only, mode 0600, never mounted | Whoever holds it can enrol any identity. |
| JWT HS256 key | `secrets/jwt.key`, mounted in every node | Verifies tokens, and also lets its holder **issue** any token (see below). |
| Bearer tokens | client memory and request headers | A stolen token works until it expires (at most 15 minutes). |

## Trust boundaries

```
 host (user, curl)                 private Compose bridge "peers"
 ----------------------------      ---------------------------------------------
 127.0.0.1:8441..8443  --TLS-->    node-x :8443  client API   server cert + JWT
                                   node-x :9443  gRPC         mutual TLS + JWT
                                   node-x :9444  peer HTTPS   mutual TLS + JWT
                                   (9443 and 9444 are not published to the host)
```

1. **Client to node.** TLS 1.3 with the lab CA. Every route except `/healthz` needs a bearer token. Users have no client certificate.
2. **Node to node.** Mutual TLS on gRPC and on the peer listener. Both sides verify the chain to the lab CA, the server name, and the URI SAN `spiffe://cw2.local/<node-id>`. The caller must be on `PEER_ALLOWLIST` and must also send a reader token whose subject equals its certificate identity.
3. **Host to container.** Only the client API ports are published, and only on 127.0.0.1.
4. **Process to disk.** The container filesystem is read-only apart from `/data` and `/tmp`; the runtime user is non-root.

## Roles

| Role | Allowed |
|---|---|
| `reader` | `GET` and `HEAD` on the client API. Also the role nodes use for each other. |
| `writer` | Everything a reader can do, plus `PUT`, `POST` and any other method. |
| no token | `GET /healthz` only (node ID and readiness, nothing else). |

401 means missing, malformed, expired, not-yet-valid or wrongly signed credentials, or the wrong issuer, audience or algorithm. 403 means a valid token whose role is not enough. A rejected request changes no state; the tests check the data folder after a 403.

## Threats and controls

| Threat | Control | Evidence |
|---|---|---|
| Eavesdropping or tampering on the network | TLS 1.3 everywhere in secure mode; plaintext to the HTTPS port gets 400 and no cleartext fallback exists (`ServeTLS` is the only serve path). | live run: plaintext 400, no-CA client fails |
| A rogue process pretends to be a peer | Client certificate required and verified against the lab CA; identity from the URI SAN, never from the Common Name or a request field. | untrusted CA and no-certificate handshakes fail |
| An enrolled but unexpected node joins | `PEER_ALLOWLIST`; a trusted certificate that is not listed gets 403. | `node-c` not enrolled: 403 |
| A node claims another node's ID | gRPC `requester_id`, event `origin` and the token subject must all equal the verified certificate identity. | `PermissionDenied` / 403 `origin_mismatch` |
| Connecting to the wrong server | The client checks the server name and the expected peer identity before it sends a token (`VerifyConnection`). | secure client refuses node-a answering for node-b |
| Token forgery or algorithm confusion | HS256 only (`WithValidMethods`), issuer, audience, `exp` and `nbf` required, subject and role checked, token length capped at 8 KiB before parsing. | supplied `jwt_contract_test.go` plus app tests |
| Privilege escalation | `writer` needed for every non-read method; reader tokens get 403. | reader `PUT` 403, folder unchanged |
| Secrets leaking | Tokens are read from files, never logged or printed; key files are never read into logs; `secrets/` is ignored by Git and `.dockerignore`. | `grep -c "eyJ\|Bearer\|PRIVATE KEY"` on logs = 0 |
| Incomplete configuration | Startup fails if a file is missing, the key is shorter than 32 bytes, the certificate identity differs from `NODE_ID`, an advertised URL is not https, or the allow-list is empty. | startup tests and live refusals |
| Resource exhaustion by a peer | Bounded bodies (4 KiB JSON, file size limit), header limit 16 KiB, read/write timeouts, gRPC message limits. | Week 7/8 limits kept |

## Week 10 additions

| Threat | Control |
|---|---|
| A captured announcement is replayed to revive a stopped peer | Durable (incarnation, sequence) watermarks per identity, kept after expiry and across restarts; a replay gets 409 and does not refresh liveness. |
| A captured client bearer token is replayed | TLS 1.3 on every path keeps tokens off the wire in clear; client tokens live at most 15 minutes and peer tokens 2 minutes; peer tokens are accepted only with the matching client certificate. **Not prevented:** there is no token ID (`jti`) store, so a stolen client token can be reused until it expires (shown in `evidence/week09/compose-secure-run.txt`). |
| A node vouches for a fake member | Gossip entries are candidates only; membership needs a direct announcement over mutual TLS from that identity. |
| A peer tricks a node into fetching from an arbitrary URL | Transfers go only to the address of an authenticated live member, https only, exact host match, no redirects. |
| Corrupt or truncated content | Size and SHA-256 from the version record are enforced by `Store.Put`; failure keeps the previous file and version. |
| A slow download overwrites a newer version | Per-name lock held from the re-check through the commit of bytes and version. |
| Two different contents under one (writer, version) | Equivocation: not installed, both records quarantined and reported. |
| Oversized gossip or catalogue | 64 KiB / 32 candidates per announcement; 4096 records and 2 MiB per catalogue. |

An enrolled node is still trusted: it can announce false file versions with valid digests of its own content, and this design does not provide Byzantine agreement.

## The shared HS256 key

HS256 is symmetric: the key that verifies a token is the same key that signs one. Every node holds `jwt.key`, so any node, or anyone who reads that file, can issue a `writer` token for any subject. That is why nodes use it to sign their own short-lived reader tokens (`sub` = node ID, 2 minutes) for peer calls. In this design a compromised node is a compromised cluster. The certificate binding limits what a stolen *token* can do on peer paths, because the subject must match the caller's certificate, but it does not limit a stolen *key*. An asymmetric algorithm (ES256 with a separate issuer holding the private key, nodes holding only the public key) would remove this; it was not used because the supplied contract fixes HS256.

## Residual risks and limits

- Local-file Docker secrets are not an encrypted vault. Protection rests on the host directory being private (0700) and on the read-only mounts.
- No revocation. Node certificates live 48 hours and tokens at most 15 minutes; rotation means a new `devcert` directory and restarting the stack.
- No rate limiting of failed authentication. Repeated 401s are cheap to produce; a production service would add a limiter and alerting.
- `/healthz` is public by design. It reveals the node ID and readiness, nothing else.
- The CW1 TCP and UDP sockets remain unauthenticated but stay loopback-only, and the cleartext `-notify` path is refused in secure mode.
- The `peer/hello` route answers an enrolled certificate without a token, because the caller does not yet know which identity it reached and must not send a token blindly. It reveals only the advertised addresses.
