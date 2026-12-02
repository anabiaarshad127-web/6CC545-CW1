---
title: "CW2 Technical Report: A Secure Peer-to-Peer File Service in Go"
subtitle: "Distributed Applications and Web Services, Weeks 6 to 10"
---

# 1. Summary and evolution from CW1

At the end of CW1 each node could report its health, register peers, keep a metadata catalogue, exchange TCP and UDP messages and read another node's catalogue over gRPC. It only described files and did not store them. It listened on loopback and had no authentication. The CW1 feedback also showed that one idle TCP client could block the server. I fixed that before Week 6: each connection now runs in its own goroutine, a semaphore caps them at 32, and the first byte must arrive before a deadline.

CW2 grows the same code base, module and tests into a three-node file service on top of the supplied wireframe contracts. A file uploaded to any node is stored atomically and announced by an event. The other nodes then copy it over mutual TLS, and a copy becomes visible only after its size and SHA-256 match. Nodes find each other through seeds at first and then through direct authenticated announcements, so the seed has no special role once the cluster has formed. With the new settings switched off the node behaves as it did in CW1, and every inherited test still passes in the final race run.

# 2. Architecture

![One node and its peers in the secure profile (docs/cw2-architecture.png)](../docs/cw2-architecture.png){width=100%}

Each node is one process (`cmd/node`) with three listeners in the secure profile: the client API (HTTPS, JWT roles), gRPC for the CW1 metadata service, and a peer HTTPS listener that requires client certificates. Behind them, `fileService` accepts uploads, `versionBook` gives each file a logical version, `storage.Store` owns the bytes under `DATA_DIR/files`, and `events.Bus` delivers events to an audit logger, a counter and the peer Forward worker. The `cluster` component runs membership and reconciliation. Other durable state lives in `DATA_DIR/state`, outside the store root, so the file API cannot serve it.

Per-node settings come from flags or environment variables. `compose.secure.yaml` starts three containers from one image on a private bridge network. Only the client API is published, on 127.0.0.1. Each node has its own volume, and its own key arrives as a read-only Docker secret. The container runs as a non-root user on a read-only root file system.

# 3. Events and storage

The bus gives each subscriber its own bounded channel, and `Publish` never blocks. If a queue is full the newest event is dropped for that subscriber and counted. I kept the wireframe's drop-newest policy so that a slow logger cannot slow down uploads. Blocking with a deadline would deliver more events, but every publisher would then wait for the slowest consumer. Only the bus closes the channels, and it does so under the same mutex that guards the non-blocking sends, so a publisher cannot send on a closed channel. In the slow-subscriber demonstration the two fast subscribers received 20 of 20 events and the slow one received 4, with 16 drops counted.

Delivery is therefore at most once. Peer notification works the same way: Forward tries each event three times with a 2 s deadline and then gives up. Events only trigger an early reconciliation; the periodic anti-entropy round repairs anything that was lost (Section 5).

`Store.Put` writes into a temporary file in the same folder, reads at most the declared size plus one byte, checks length and digest, calls `fsync` and renames under the write lock. A reader sees either the old file or the new one, and a failed upload leaves nothing behind. `Recover` runs before the node reports ready: it deletes leftover temporary files, skips symbolic links without following them and re-hashes every committed file. Each 64 KiB write costs about 0.9 ms, mostly in `fsync`. I accepted this because losing an acknowledged file in a crash would be worse.

# 4. Security

All secure-mode traffic uses TLS 1.3. The client API needs a server certificate trusted through the lab CA and a bearer token; every route except `/healthz` needs `reader` for GET and HEAD and `writer` otherwise. Token validation uses `golang-jwt/v5` with HS256 as the only accepted algorithm, and it requires issuer, audience, `exp` and `nbf`. It also checks the subject and role and caps the token at 8 KiB before parsing. A credential problem gives 401 with `WWW-Authenticate`; a valid token without the role gives 403. In the live run a reader's upload got 403 and the data folder stayed empty, while the writer's upload got 201.

Between nodes, identity comes from the URI SAN `spiffe://cw2.local/<id>` of a certificate verified against the CA. No request field can set it. gRPC uses `grpc.Creds` and an interceptor, and `ListFiles` rejects a `requester_id` that differs from the certificate identity. On the peer listener a valid certificate is not enough. The caller must also be on `PEER_ALLOWLIST` and send a reader token whose subject matches its certificate identity. The client side checks the server's identity in `VerifyConnection` before any token is written. If the configuration is incomplete, for example a missing key or a certificate issued to another node, the node stops before any listener opens.

The weakest point is the shared HS256 key. The same key signs and verifies tokens, so any node, or anyone who can read `jwt.key`, can create a writer token. An asymmetric algorithm with a separate issuer would fix this, but the supplied contract requires HS256. The threat model (`docs/threat-model.md`) records this, the lack of revocation and the lack of rate limiting for repeated 401 responses.

# 5. Membership, transfer and conflicts

Every second a node announces itself to its live members, its candidates and any seed whose identity it knows. An announcement carries the node ID, its peer URL, an incarnation and a sequence. The receiver accepts it only if the ID equals the identity proven by the TLS handshake and the pair (incarnation, sequence) is above the stored watermark for that identity. The incarnation is advanced and synced to disk before the first announcement after each start. Watermarks are written after each acceptance, survive expiry and restarts, and are restored before any listener opens. A replayed announcement gets 409 and does not count as a sign of life. One test keeps replaying an announcement for longer than the TTL, and the peer still expires. Addresses learnt from seeds or from other nodes' lists stay candidates until the node behind them announces itself directly. A seed is first asked over mutual TLS which node it is.

Liveness uses local receive time only. With a 1 s heartbeat and a 4 s TTL, a stopped peer was reported expired 4 to 5 s after its last announcement. Expiry means only that no acceptable message arrived, so a partitioned peer looks the same as a stopped one.

Each file has a logical version and a writer ID. A local write gets one more than the highest version the node has seen, which works as a persisted Lamport counter (Lamport, 1978). Wall-clock time plays no part in the ordering. `syncstate.Compare` applies three rules in this order:

1. the higher logical version wins;
2. with equal versions, the writer ID that is larger in alphabetical order wins, so node-c beats node-b;
3. the same writer and version with different content is an equivocation: nothing is installed, the local file is kept and both records are quarantined and reported.

The hash is never used to pick a winner, because a tie-break on the hash would hide a protocol error.

Two workers run reconciliation from a bounded queue that is fed by events, joins and a 5 s anti-entropy tick (Demers et al., 1987). A worker fetches the peer's versioned catalogue and plans with `syncstate.PlanWithConflicts`. For each winner it takes a per-name lock and re-reads the current version, dropping the proposal if it no longer wins. Only then does it run `transfer.Fetch`, which accepts only https, the member's authenticated host, no redirects and a 30 s deadline, and commits through `Store.Put` with the expected size and digest. The version record is written only after the bytes are in place, and a failed transfer changes neither. The check has to come before the download, because `Store.Put` replaces the file as soon as the download completes.

I moved version metadata to a JSON catalogue on the peer listener rather than change the Protocol Buffers file, whose generated code I could not regenerate on this machine.

# 6. Testing and evaluation

All results in this section come from one commit built with one toolchain. `go env GOVERSION` printed go1.25.1 (linux/amd64, `GOTOOLCHAIN=local`) on the host and inside the image that compiled the containers, and `go.mod` requires go 1.25.0. Some older weekly transcripts used Go 1.24.7 or 1.26.8, as their records say, but nothing here relies on them.

`go vet` reports nothing, and the ordinary and acceptance suites pass with and without the race detector. With `-race -tags acceptance`, 151 tests and subtests passed and none failed, including every supplied contract test and all CW1 tests. Node tests start real processes with their own keys and cover roles, certificates, seed loss, replay, failed transfers and a local write racing a remote install. The race detector can only report on interleavings that actually happened in these runs.

## Conflict resolution

After the review I added a test for two equal versions from different writers. node-b and node-c each wrote `same.txt` five times while isolated, so both held version 5 with different content (SHA-256 `e6621765…` and `929dbd48…`). node-a then started empty and received the two versions. In run A node-b's copy arrived first: node-a installed it, and when node-c joined, all three nodes changed to node-c's copy at version 5. In run B node-c's copy arrived first and stayed; node-b replaced its own copy with node-c's. Both runs used three containers with fresh volumes (`scripts/week10-conflict-check.sh`, `evidence/week10/conflict-run.txt`). Nothing was quarantined, and two later anti-entropy rounds made no further changes. The same scenario also passes as a node test and as a package test.

An honest node never produces an equivocation, so I tested it through the node's version book. A node holding (5, node-c, X) that received (5, node-c, Y) returned `ErrEquivocation` in both orders. It fetched nothing, kept X and quarantined the pair.

The final run also includes two racing writes of one name on node-b and node-c, and their outcome depends on timing. node-b's write got 200, meaning it replaced an existing file: node-b had already received node-c's version 2, so its own write became version 3 and won everywhere by rule 1. The evidence for rule 2 is the controlled version 5 test above.

## Docker deployment

The final acceptance script ran three containers from one image on Docker Engine 29.9.3 with Compose v5.7.1. Each container had its own volume and reached the others by service name (`node-a:9444`, `node-b:9443`) on the private bridge. In the cleartext lab profile a file kept its SHA-256 after all containers were stopped and started, and again after `down` and `up`.

In the secure profile every node listed the other two as members, and a file uploaded to node-a had the same SHA-256 on all three. I then stopped node-a, the seed. node-b and node-c expired it and went on exchanging a new file. When node-a came back with incarnation 2, the others accepted it and it fetched the file it had missed. A restarted node-b kept its data, no volume contained a temporary file, and the logs contained no credential strings.

The security script ran against the same kind of stack. Tokens signed with another key, expired, issued for another audience or issuer, malformed, or sent as Basic all got 401, and a reader's upload got 403. A certificate from another CA, a wrong host name and TLS 1.2 were all refused. On node-b's peer listener, node-a's certificate with node-a's token got 200. Requests with no client certificate, with a certificate from another CA, or with a token for node-c were refused.

The base images are the main limitation. My build machine could not reach Docker Hub, so I built two images locally: the official go1.25.1 linux/amd64 distribution on Ubuntu 24.04 with gcc, and Ubuntu 24.04 for the runtime. The Dockerfile takes both as build arguments. Its defaults are still `golang:1.27.3-bookworm` and `debian:bookworm-slim`, and `.env` pointed the run at the local images; the approved image would change only the toolchain. All ports are published on 127.0.0.1 and everything ran on one host, so these runs say nothing about behaviour across separate machines or under real network loss.

# 7. Limitations and future work

- Convergence is eventual. It assumes that peers talk to each other sooner or later, apply the same rule and keep their state, and it gives no consensus guarantee. An enrolled node can still publish false versions of its own files, so a Byzantine node would break it.
- The conflict rule is deterministic but throws away the losing concurrent edit; a conflict archive would keep it. Deletion is not modelled, so a removed file would come back from a peer.
- Events are lost on overflow or restart. Anti-entropy still copies the data, only later.
- Security rests on a shared HS256 key, local-file secrets, no revocation and no limiter for failed logins.
- Per-name locking can stall same-name work for up to the transfer deadline.

With more time I would move token signing to ES256 with a separate issuer, add tombstones and a conflict archive, and replace the per-name lock with staged downloads.

# References

Demers, A. et al. (1987) 'Epidemic algorithms for replicated database maintenance', *Proceedings of the 6th ACM Symposium on Principles of Distributed Computing*, pp. 1–12.

Jones, M., Bradley, J. and Sakimura, N. (2015) *JSON Web Token (JWT)*. RFC 7519. IETF.

Jones, M. and Hardt, D. (2012) *The OAuth 2.0 Authorization Framework: Bearer Token Usage*. RFC 6750. IETF.

Lamport, L. (1978) 'Time, clocks, and the ordering of events in a distributed system', *Communications of the ACM*, 21(7), pp. 558–565.

Rescorla, E. (2018) *The Transport Layer Security (TLS) Protocol Version 1.3*. RFC 8446. IETF.

The Go Authors (2026) *Go documentation: crypto/tls, net/http, os, sync and the race detector*. Available at: https://go.dev/doc/ (Accessed: 2 December 2026).

Supplied module material: CW2 weekly workbooks and wireframe packs for Weeks 6 to 10 and the Final Integration Guide.

# AI-use declaration

The supplied wireframes provided the package contracts and their tests, `cmd/devcert`, `cmd/devtoken`, `cmd/probe` and the Compose files. The rest of the Weeks 6 to 10 work was done with substantial help from AI tools.

For CW2 I used Claude (Anthropic). It explained the briefs and the wireframe contracts and wrote most of the code for the TODOs and the node integration, as well as the added package and node tests and the check scripts in `scripts/`. It also ran the Go suites and the Docker Compose runs behind the transcripts in `evidence/`, diagnosed the failures recorded there, and drafted this report, the evidence records and the implementation log, which it revised after the review.

For CW1, the evidence records state that ChatGPT (OpenAI) was used to explain requirements, troubleshoot Go and Git commands, suggest tests and structure the evidence.

Every number and output quoted in this report comes from a transcript in `evidence/` that a script wrote while it ran. The corrections after the review came from running the tests again; no transcript was edited by hand. I am responsible for this submission and for explaining the design and the code in the viva.

# Appendix: evidence screenshots

These images show excerpts of the recorded transcripts named in each caption, copied unchanged (Docker build progress lines are omitted). They are not part of the word count.

![Three containers, one per node: service-name aliases and a separate volume each (evidence/week08/compose-run.txt)](../evidence/screenshots/02-week08-three-containers.png){width=100%}

![Stopping and starting the containers keeps the data (evidence/week08/compose-run.txt)](../evidence/screenshots/03-week08-restart-persistence.png){width=100%}

![Invalid credentials and certificate checks on the secure deployment (evidence/week09/compose-secure-run.txt)](../evidence/screenshots/05-week09-credentials-certificates.png){width=100%}

![Conflict run A: node-b's version 5 arrives first, node-c's version 5 wins everywhere (evidence/week10/conflict-run.txt)](../evidence/screenshots/06-week10-conflict-run-A.png){width=100%}

![Conflict run B: the reverse order gives the same result (evidence/week10/conflict-run.txt)](../evidence/screenshots/07-week10-conflict-run-B.png){width=100%}

![Same writer, same version, different content: equivocation in both orders (evidence/week10/conflict-run.txt)](../evidence/screenshots/08-week10-equivocation.png){width=100%}

![Final run: seed stopped, restart with incarnation 2, data kept (evidence/final/acceptance-run.txt)](../evidence/screenshots/10-final-seed-stop-restart.png){width=100%}
