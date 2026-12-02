# CW2 evidence record — Week 9

Student number: (to be added)
Week and task: Week 9, Tasks 9.1 to 9.9 (CW2-AT4; startup and shutdown support CW2-AT7)
Immutable tag and full commit hash: `week09` (hash: `git rev-parse week09`)
Date/time and timezone: 2026-12-02, Asia/Karachi (UTC+05:00)
OS, architecture, go version, CGO_ENABLED, C compiler: linux/amd64, go1.24.7, CGO_ENABLED=1, gcc 13.3.0 (build machine)
Docker/Compose versions and image digest where relevant: Container runs: Docker Engine 29.9.3, Compose v5.7.1, with locally built base images because Docker Hub was unreachable (`evidence/final/container-environment.md`).

## Threats and roles (Task 9.1)

`docs/threat-model.md` lists the assets, the trust boundaries (host to client API; node to node on the private bridge; host to container; process to disk), the threats with their controls, and the residual risks. Roles: `reader` may read, `writer` may read and write, no token reaches only `/healthz`. The shared HS256 key verifies and also issues tokens, so every node, or anyone who reads `jwt.key`, can mint a writer token. That limit is stated, not hidden.

## Exact commands and working directory

From `source/`: `sh scripts/check-cw2.sh smoke`, the supplied security and devcert tests with `-tags acceptance`, the events, storage and security acceptance suites with `-race`, the Week 9 node tests with `-race -v`, the full ordinary and `-race -tags acceptance` suites, `go vet ./...`, `gofmt -l .` and a search for `InsecureSkipVerify` (`test-output.txt`).

From a scratch folder outside the repository: `devcert`, `openssl x509` inspection, `devtoken` into 0600 files, four refused startups, three real nodes configured with the `compose.secure.yaml` variables on 127.0.0.1, then the client API, peer listener and gRPC checks and a SIGTERM stop (`local-three-nodes-secure.txt`). From the submission root: `docker compose -f compose.secure.yaml config` with empty placeholder secret files (`compose-secure-config.txt`).

## Expected behaviour and requirement

CW2-AT4: verified TLS 1.3 on every network path of the secure profile; JWT validation with 401/403 semantics; mutual TLS between nodes with identity bound to the certificate; failure to start on incomplete security configuration; no credentials in logs or evidence.

## Observed output

- Supplied tests: `jwt_contract_test.go`, `tls_contract_test.go`, the security smoke test and `cmd/devcert` tests pass with `-tags acceptance` and `-race`. Every suite passes with `go test -race -tags acceptance ./...`. `go vet` reports nothing; `gofmt -l` lists nothing. `InsecureSkipVerify` appears only in two comments and in a guard that refuses a client configuration with it set.
- Added tests (`internal/app/secure_test.go`, real nodes, throw-away PKI from `internal/testpki`):
  - client API: plaintext to the HTTPS port gets 400; a client without the lab CA cannot connect; `/healthz` is public; missing, Basic, empty, expired, wrongly signed, wrong-audience and garbage tokens get 401 with `WWW-Authenticate`; a reader `PUT` gets 403 and the data folder stays empty; writer `PUT` 201; reader `GET` returns the bytes.
  - peers: node-b discovers node-a over the peer listener and registers the certificate identity; `remote-files` over gRPC with mutual TLS; node-b's `file.added` reaches node-a over mutual TLS; no client certificate and an untrusted CA both fail the handshake; a trusted but non-enrolled `node-c` gets 403; an enrolled certificate without a token gets 401; a token for another subject gets 403; an event with another `origin` gets 403; file transfer with certificate and bound token returns the content and its SHA-256; peer routes are 404 on the client API.
  - gRPC: plaintext fails; no token `Unauthenticated`; token subject mismatch, `requester_id` mismatch and the node's own identity `PermissionDenied`; the correct identity `OK`; the secure client refuses a server whose certificate is not the expected peer.
  - startup: a certificate for another node, a missing or 9-byte JWT key, a missing CA and a key that does not match the certificate all stop `Run`; an empty CA, an `http://` advertise, an empty allow-list, a gRPC-style seed and `-notify` are refused by configuration.
- Live run (`local-three-nodes-secure.txt`):
  - `devcert` made the CA (7 days, `CA:TRUE`) and node certificates (48 hours, server and client EKU, SANs `node-a`, `localhost`, `127.0.0.1`, `spiffe://cw2.local/node-a`); `secrets/` is 0700 and `ca.key` 0600.
  - Four refused startups: no `SECURITY_MODE` (exit 2), node-b's certificate for node-a (exit 1), a missing JWT key (exit 1), an `http://` advertise (exit 2).
  - Three nodes logged `ready (TLS 1.3 …)` and each registered its seed "over mutual TLS" under the certificate identity.
  - `probe -ca` exited 0 for each node. Plaintext got 400; curl without the lab CA exited 60.
  - No token: 401 `missing_or_malformed_token`. `not.a.jwt`: 401 `invalid_token`. Reader `PUT`: 403 `insufficient_role` and the folder stayed empty. Writer `PUT`: 201. Reader `GET`: 200 with the content.
  - node-c listed node-a's catalogue over gRPC with mutual TLS. node-a's event reached node-b (`forward_sent 1` on node-a, `peer.file.added` on node-b).
  - Real peer endpoint: no client certificate, curl exit 55 (handshake refused); a node-b certificate from another CA, exit 56; enrolled certificate without a token, 401; student token, 403 `token_subject_mismatch`; a token with subject node-b, 200 with the content and its hash.
  - `grep -c "eyJ|Bearer|PRIVATE KEY"` over the three logs: 0, 0, 0. SIGTERM: all three `stopped cleanly`.

Pass / fail / not run: pass for the Go suites, the process run, `compose config` and the container run. `scripts/week09-security-check.sh` (`compose-secure-run.txt`, run later on the final commit) showed: three secure containers healthy through `probe -ca`; plaintext 400; no lab CA curl exit 60; no token 401 with `WWW-Authenticate`; reader `PUT` 403; writer `PUT` 201; every node listing the other two by service name; node-c reading node-a's catalogue over gRPC with mutual TLS; node-b receiving node-a's event; a probe from inside node-a to node-b's peer listener without a client certificate refused with `tls: certificate required`; peer ports not reachable from the host; no credential strings in the logs; clean stop. The first attempt failed closed because the script had set `umask 077` before `devcert`, so the non-root containers could not read their secrets; the script was fixed.

## Interpretation and limits

- The process run used 127.0.0.1 and different ports in place of service names; the certificates' `127.0.0.1` SAN made that possible. Docker networking is covered by the container script.
- A trusted certificate is necessary but not sufficient: an allow-list and a token bound to the same identity are also required on every peer path except `hello`, which reveals only advertised addresses.
- The HS256 key is shared, so a compromised node is a compromised cluster (see the threat model).
- There is no revocation and no limiter for repeated 401s.

## Design decision and alternative

Peer identity is the URI SAN `spiffe://cw2.local/<id>` from a verified chain, checked on both sides of every handshake before any token is sent. The alternative, trusting `node_id` or `requester_id` fields, is what Week 8 did in the closed lab and is exactly what this week removes. Peer discovery moved from gRPC to the peer HTTPS listener so that a node learns an identity from a certificate before it registers anything, and so that Week 10 announcements and file transfer share one mutually authenticated endpoint.

## Build environment

Go 1.24.7 with gcc for the process run; the container run used Go 1.26.8 (see `evidence/final/container-environment.md`). `go.mod` gained only `github.com/golang-jwt/jwt/v5 v5.3.1` as `DEPENDENCIES_CW2.md` instructs. I will rerun the Go commands and `scripts/week09-security-check.sh` with the approved toolchain and Docker before submission.

## AI/source acknowledgement

Supplied Week 9 pack (`internal/security` contracts and tests, `cmd/devcert`, `cmd/devtoken`, `compose.secure.yaml`, `DEPENDENCIES_CW2.md`); Go `crypto/tls` and `crypto/x509` documentation; gRPC-Go credentials and interceptor documentation; RFC 6750 (bearer tokens), RFC 7519 (JWT), RFC 8446 (TLS 1.3); OWASP JWT guidance. I received partial support from AI with this week's work and checked the code and results myself.

No tokens, passwords, real personal data or private keys are in this record or the evidence files.

## Rerun after review (commit c3d693e, Go 1.25.1)

`compose-secure-run.txt` was recorded again with the extended `scripts/week09-security-check.sh` on the three secure containers.

Authorised communication:
- Every node listed the other two as peers.
- node-c read node-a's catalogue over gRPC with mutual TLS.
- node-b received node-a's event on its peer listener.
- node-a's certificate and token got 200 on node-b's peer listener.

Requests that were rejected:
- A request with no token got 401, and a reader's upload got 403.
- These tokens all got 401: signed with another key, expired, for another audience, from another issuer, malformed, and Basic instead of Bearer.
- Certificate validation:
  - curl without the lab CA exited with 60.
  - A rogue CA was refused.
  - A wrong host name exited with 60.
  - TLS 1.2 was refused.
- On the peer listener:
  - no client certificate, or a certificate from another CA: handshake refused;
  - node-a's certificate with a token for node-c: 403 `token_subject_mismatch`;
  - a forged token: 401.
- The logs contained 0 credential strings.
