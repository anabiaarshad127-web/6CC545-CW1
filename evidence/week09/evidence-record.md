# Week 9 Evidence Record

**Week:** Week 9, Tasks 9.1 to 9.9 (CW2-AT4; startup and shutdown support CW2-AT7)

**Repository URL:** `https://github.com/anabiaarshad127-web/6CC545-CW1.git` (private repository)

**Immutable tag:** `week09` 

**Commit hash:** `fce164474ea93c3da360af69b2ce95dac7aebd1b`

**Go version / OS:** go1.24.7 linux/amd64, CGO_ENABLED=1, gcc 13.3.0 for the Go suites and the process run (checkpoint, 2026-12-02, Asia/Karachi). Container run: Docker Engine 29.9.3, Compose v5.7.1, go1.25.1 on the host and in the build image.

**Protocol Buffers compiler:** protoc 36.2 (`v7.36.2` in the generated-file headers), protoc-gen-go v1.36.6, protoc-gen-go-grpc v1.5.1. Not installed on the CW2 build machine; nothing was regenerated this week.

**Evidence files:** `test-output.txt`, `local-three-nodes-secure.txt`, `compose-secure-config.txt`, `compose-secure-run.txt` (container run, recorded again on the final code); threat model in `docs/threat-model.md`.

## Commands actually executed

From `source/`, on the checkpoint (`test-output.txt`):

```bash id="v9c2sa"
sh scripts/check-cw2.sh smoke
go test -tags acceptance ./internal/security ./cmd/devcert -count=1 -timeout 30s -v
go test -race -tags acceptance ./internal/events ./internal/storage ./internal/security -count=1 -timeout 60s
go test -race ./internal/app ./internal/rpcfiles ./internal/config -run "Week09|Week08|Week01" -count=1 -v
go test ./... -count=1
go test -race -tags acceptance ./... -count=1
go vet ./...
gofmt -l .
grep -rn "InsecureSkipVerify" --include=\*.go . | grep -v \_test.go
```

Three secure processes from a scratch folder (`local-three-nodes-secure.txt`):

```bash id="q4n8tx"
devcert -out secrets; ls -l secrets secrets/node-a
openssl x509 -in secrets/node-a/server.crt -noout -subject -issuer -dates -ext subjectAltName,extendedKeyUsage
devtoken -key secrets/jwt.key -role reader -sub student -ttl 10m > tok.reader (and -role writer)
four refused startups: no SECURITY_MODE, node-b's certificate for node-a, missing JWT key, http:// advertise
three nodes with the compose.secure.yaml variables on 127.0.0.1; probe -url https://localhost:844{1,2,3}/healthz -ca secrets/ca.crt
curl requests to the client API, the peer listener (with and without client certificates) and gRPC (via /v1/remote-files)
grep -c -E "eyJ|Bearer|PRIVATE KEY" node-*.log
```

Containers (`compose-secure-run.txt`, `bash scripts/week09-security-check.sh`):

```bash id="p3w8my"
(cd source && go run ./cmd/devcert -out ../secrets); ls -ld secrets; openssl x509 ... -ext subjectAltName,extendedKeyUsage
docker compose -f compose.secure.yaml config --quiet
docker compose -f compose.secure.yaml down -v; docker compose -f compose.secure.yaml up --build -d; ... ps
curl --cacert secrets/ca.crt https://localhost:844{1,2,3}/healthz
plaintext, no lab CA, no token, reader PUT, writer PUT, /v1/peers on each node, gRPC node-c -> node-a, peer event on node-b
six invalid tokens; rogue CA; wrong host name; --tls-max 1.2
peer listener of node-b on the bridge address: authorised node, no client certificate, rogue client certificate, token for another node, forged token
docker compose -f compose.secure.yaml run --rm --no-deps -e <setting>= node-a (five settings)
docker compose -f compose.secure.yaml logs | grep -c -E 'eyJ|Bearer|PRIVATE KEY'
docker compose -f compose.secure.yaml stop; ... down
```

## Observed results

Each item below names the transcript it comes from: P = `local-three-nodes-secure.txt`, C = `compose-secure-run.txt`, T = Go tests.

**Valid authorised requests succeed.**

- A writer `PUT` returned 201, and a reader `GET` returned the content (P, C).
- A valid reader token got 200 (C).
- Each node listed the other two as peers (C).
- node-c read node-a's catalogue over gRPC with mutual TLS (P, C).
- node-b received node-a's `file.added` event on its peer listener (P, C).
- node-a's certificate together with node-a's token got 200 on node-b's peer listener (C).

**Missing or invalid tokens are rejected.**

- No token: 401 `missing_or_malformed_token` with `WWW-Authenticate: Bearer` (P, C).
- These tokens all got 401 (C): one signed with another key, an expired one, one for another audience, one from another issuer, a malformed one, and Basic instead of Bearer.
- In T, empty, garbage and wrong-audience tokens also got 401.
- Limitation shown deliberately (C, final rerun): the same valid reader token sent a second time is accepted again (200). Bearer tokens carry no identifier that the node records, so a captured token can be replayed until it expires; TLS, the 15-minute client lifetime and certificate-bound two-minute peer tokens reduce this risk but do not remove it.

**Users without the right permission are rejected.**

- A reader's `PUT` got 403 `insufficient_role`, and the data folder stayed empty (P, C).
- On the peer listener (P, C):
  - a token for another identity got 403 `token_subject_mismatch`;
  - a trusted but not enrolled `node-c` certificate got 403 (T).

**TLS and mutual TLS.**

- gRPC authentication and authorisation (`TestWeek09_GRPCRejectsUnauthenticatedCallers`, T): the server requires a client certificate from the lab CA, and an interceptor checks every call before the handler:
  - plaintext fails;
  - no token returns `Unauthenticated`;
  - a token subject different from the certificate identity returns `PermissionDenied`;
  - `requester_id` different from it returns `PermissionDenied`;
  - the node's own identity returns `PermissionDenied`;
  - the enrolled identity with its own reader token returns `OK`.
  
  node-c read node-a's catalogue over gRPC with mutual TLS (C).
- Every network path of the secure profile uses TLS 1.3. Plaintext to the HTTPS port got 400, and `--tls-max 1.2` was refused (C).
- On the peer listener and on gRPC, both sides present certificates. The node identity is the URI SAN `spiffe://cw2.local/<id>`, checked against the allow-list before any token is sent.
- `openssl` shows node certificates valid for 48 hours with server and client EKU and SANs `node-a`, `localhost`, `127.0.0.1` and `spiffe://cw2.local/node-a`.

**Untrusted certificates are rejected.**

- curl without the lab CA exited 60.
- A rogue CA with the same name but another key exited 35.
- A host name not in the certificate (`wrong-name.test`) exited 60.
- On the peer listener (P, C):
  - no client certificate: handshake refused, curl 56, and `tls: certificate required` from inside node-a;
  - a client certificate from another CA: curl 56.
- The secure gRPC client refused a server whose certificate was not the expected peer (T).

**The node refuses to start without its security settings.** In C, with one setting changed each time:

- `JWT_KEY_FILE` empty: exit 2, `SECURITY_MODE=required needs JWT_KEY_FILE`;
- `TLS_CERT_FILE` empty: exit 2;
- `CA_FILE` pointing at a missing file: exit 1, `read CA bundle ... no such file`;
- `PEER_ALLOWLIST` empty: exit 2;
- `SECURITY_MODE` empty: exit 2.

P adds node-b's certificate used for node-a (exit 1) and an `http://` advertise (exit 2). T adds a 9-byte JWT key and a key that does not match its certificate.

**No secrets in the evidence.**

- The logs contained 0 matches for `eyJ|Bearer|PRIVATE KEY` (P: 0, 0, 0; C: 0).
- Tokens were written to a private temporary folder and never printed. `secrets/` was 0700 with `ca.key` 0600, was created fresh for each run, was deleted afterwards and is ignored by Git.
- `InsecureSkipVerify` appears in no production code path except a guard that refuses it.

**Suites.** All packages passed with `go test -race -tags acceptance ./...`. `go vet` and `gofmt -l` reported nothing.

**Failure corrected.** The first container attempt failed closed: the script had set `umask 077` before `devcert`, so the non-root containers could not read their secret files. The script now sets the umask after `devcert`.

## Design decision and alternative

Peer identity comes from the URI SAN of a verified certificate chain and is checked on both sides of every handshake. A peer request also needs a JWT whose subject equals that identity. The alternative was to trust `node_id` or `requester_id` fields in messages, which is what Week 8 did in the closed lab; that is exactly what this week removes.

Peer discovery moved from gRPC to a separate HTTPS peer listener (port 9444). A node therefore learns an identity from a certificate before it registers anything, and the Week 10 announcements and file transfer share one mutually authenticated endpoint.

**Roles:**

- `reader` may read;
- `writer` may read and write;
- a request with no token reaches only `/healthz`.

## Remaining limitations

- The HS256 key is shared. Every node, or anyone who can read `jwt.key`, can mint a writer token, so a compromised node compromises the cluster. Asymmetric signing (ES256 with a separate issuer) would remove this; the supplied contract fixes HS256 (`docs/threat-model.md`).
- There is no certificate or token revocation, and there is no rate limit on repeated 401 responses.
- The CA and certificates come from the lab tool `devcert`. They are short-lived, but they are not managed by a real PKI.
- The process run used 127.0.0.1 with different ports; the container run covers Docker networking.

## Sources and AI-use disclosure

- Supplied Week 9 pack: `internal/security` contracts and tests, `cmd/devcert`, `cmd/devtoken`, `compose.secure.yaml` and `DEPENDENCIES_CW2.md`. `go.mod` gained only `github.com/golang-jwt/jwt/v5 v5.3.1`, as that file instructs.
- Go `crypto/tls` and `crypto/x509` documentation; gRPC-Go credentials and interceptors; RFC 6750, RFC 7519 and RFC 8446; OWASP JWT guidance.

Generative AI tools helped with parts of this week's wording. I checked every negative tests above (each control must fail closed in a test and in the container run), with `openssl` output and with the log search for credentials.

No tokens, passwords, real personal data or private keys are in this record or the evidence files.