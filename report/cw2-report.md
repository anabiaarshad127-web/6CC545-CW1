---
title: "CW2 Technical Report: A Secure Peer-to-Peer File Service in Go"
subtitle: "Distributed Applications and Web Services, Weeks 6 to 10"
---

# 1. Summary and evolution from CW1

At the end of CW1 each node could report its health, register peers, keep a metadata catalogue, exchange TCP and UDP messages and read another node's catalogue over gRPC. It described files without storing them, listened on loopback only and had no authentication. The feedback also showed that one idle TCP client could block the server, and I fixed that before Week 6 with a per-connection goroutine, a semaphore of 32 and a first-byte deadline.

In CW2 I extended the same code base, module and CW1 tests into a three-node file service built on the supplied wireframe contracts. A file uploaded to any node is stored atomically, announced by an event, and copied to the other nodes over mutual TLS, where it becomes visible only after its size and SHA-256 match. Nodes learn about each other from seeds and then from direct authenticated announcements, so the seed is not a coordinator. Without the new settings the node still behaves exactly as in CW1, and every inherited test passes in the final race run.

# 2. Architecture

![One node and its peers in the secure profile (docs/cw2-architecture.png)](../docs/cw2-architecture.png){width=100%}

Each node is one process (`cmd/node`) with three listeners in the secure profile: the client API (HTTPS, JWT roles), gRPC for the CW1 metadata service, and a peer HTTPS listener that requires client certificates. Behind them, `fileService` accepts uploads, `versionBook` gives each file a logical version, `storage.Store` owns the bytes under `DATA_DIR/files`, and `events.Bus` delivers events to an audit logger, a counter and the peer Forward worker. The `cluster` component runs membership and reconciliation. Durable state that is not file content lives in `DATA_DIR/state`, outside the store root, so it can never be served as a file.

Per-node settings come from flags or environment variables. `compose.secure.yaml` starts three containers from one image on a private bridge network. Only the client API is published, and only on 127.0.0.1. Each node gets its own volume and only its own key as a read-only Docker secret. The runtime user is non-root and the root file system is read-only.

# 3. Events and storage

The bus gives each subscriber its own bounded channel, and `Publish` never blocks. If a queue is full the newest event is dropped for that subscriber and counted. I kept the wireframe's drop-newest policy because a slow logger must not slow down uploads; blocking with a deadline would give stronger delivery but would couple every publisher to the slowest consumer. The bus is the only owner of the channels and closes them under the same mutex that guards the non-blocking sends, so a publisher can never send on a closed channel. In the slow-subscriber demonstration the two fast subscribers received 20 of 20 events and the slow one received 4, with 16 drops counted.

Delivery is therefore at most once, and peer notification has the same property: Forward tries each event three times with a 2 s deadline and then drops it. I do not treat events as the source of truth. They trigger an early reconciliation, and the periodic anti-entropy round repairs anything lost (Section 5).

`Store.Put` writes into a temporary file in the same folder, reads at most the declared size plus one byte, checks length and digest, calls `fsync` and renames under the write lock. A reader therefore sees the old file or the new one, never a mixture, and a failed upload leaves nothing behind. `Recover` runs before the node reports ready: it deletes leftover temporary files, skips symbolic links without following them and re-hashes every committed file. The cost is about 0.9 ms per 64 KiB write, mostly the `fsync`. I accepted that cost, because losing an acknowledged file after a crash would be worse.

# 4. Security

All secure-mode traffic uses TLS 1.3. The client API needs a server certificate trusted through the lab CA and a bearer token; every route except `/healthz` needs `reader` for GET and HEAD and `writer` otherwise. Token validation uses `golang-jwt/v5` with HS256 as the only accepted algorithm, and it requires issuer, audience, `exp` and `nbf`. It also checks the subject and role and caps the token at 8 KiB before parsing. A credential problem gives 401 with `WWW-Authenticate`; a valid token without the role gives 403. In the live run a reader's upload got 403 and the data folder stayed empty, while the writer's upload got 201.

Between nodes the identity is the URI SAN `spiffe://cw2.local/<id>` of a certificate verified against the CA, never a request field. gRPC uses `grpc.Creds` and an interceptor, and `ListFiles` rejects a `requester_id` that differs from the certificate identity. On the peer listener a certificate alone is not authorisation: the caller must be on `PEER_ALLOWLIST` and must also send a reader token whose subject equals its certificate identity. The client side checks the server's identity in `VerifyConnection` before any token is written. Incomplete configuration stops the node before any listener opens, for example a certificate for another node or a missing key.

The main weakness is the shared HS256 key. The key that verifies tokens also signs them, so any node, or anyone who reads `jwt.key`, can mint a writer token. An asymmetric algorithm with a separate issuer would remove this, but the supplied contract fixes HS256. The threat model (`docs/threat-model.md`) records this, the lack of revocation and the lack of rate limiting for repeated 401 responses.

# 5. Membership, transfer and conflicts

Every second a node announces itself to its live members, its candidates and any seed whose identity it knows. An announcement carries the node ID, its peer URL, an incarnation and a sequence. The receiver accepts it only if the ID equals the identity proven by the TLS handshake and the pair (incarnation, sequence) is above the stored watermark for that identity. The incarnation is advanced and synced to disk before the first announcement after each start. Watermarks are written after each acceptance, survive expiry and restarts, and are restored before any listener opens. A replayed announcement gets 409 and does not refresh liveness; a test replays one for longer than the TTL and the peer still expires. Addresses from seeds or other nodes' lists are only candidates. They become members when they announce themselves directly, and a seed is first asked who it is over mutual TLS.

Liveness uses local receive time only. With a 1 s heartbeat and a 4 s TTL, a stopped peer was reported expired 4 to 5 s after its last announcement. Expiry only means that no acceptable message arrived; a partitioned peer looks the same as a stopped one.

Each file has a logical version and a writer ID. A local write takes one more than the highest version this node has observed, a persisted Lamport-style counter (Lamport, 1978). The node never uses wall-clock time for ordering. `syncstate.Compare` applies three rules in this order:

1. the higher logical version wins;
2. with equal versions, the writer ID that is larger in alphabetical order wins, so node-c beats node-b;
3. the same writer and version with different content is an equivocation: nothing is installed, the local file is kept and both records are quarantined and reported.

A tie-break on the hash would hide a protocol error, so the hash is never used to choose a winner.

Reconciliation is run by two workers from a bounded queue, fed by events, joins and a 5 s anti-entropy tick (Demers et al., 1987). A worker fetches the peer's versioned catalogue and plans with `syncstate.PlanWithConflicts`. For each winner it takes a per-name lock and re-reads the current version, dropping the proposal if it no longer wins. Only then does it run `transfer.Fetch`, which accepts only https, the member's authenticated host, no redirects and a 30 s deadline, and commits through `Store.Put` with the expected size and digest. The version record is installed after the bytes exist, and a failed transfer leaves both unchanged. Checking only after the download would be too late, because `Store.Put` has already replaced the file.

I moved version metadata to a JSON catalogue on the peer listener rather than change the Protocol Buffers file, whose generated code I could not regenerate on this machine.

# 6. Testing and evaluation

All results below come from one commit and one toolchain. `go env GOVERSION` reported go1.25.1 (linux/amd64, `GOTOOLCHAIN=local`) on the host, and the image that compiled the containers reported the same version; `go.mod` requires go 1.25.0. Older weekly transcripts used Go 1.24.7 or 1.26.8, as their records state; no result here depends on them.

The tree passes `go vet`, the ordinary suite, the acceptance suite and both suites under the race detector: 151 tests and subtests passed with `-race -tags acceptance` and none failed. These include every supplied contract test and the CW1 tests. Node tests start real processes with keys generated per test and cover the role and certificate cases, membership with the seed stopped and restarted, replay across a restart, failed transfers that keep the old file, and a local write racing a remote install. A race-detector pass covers only the interleavings that ran.

**Conflict resolution.** After review I tested the policy with the case it is most easily confused on. node-b and node-c each wrote `same.txt` five times while isolated, so both held version 5 with different content (SHA-256 `e6621765…` and `929dbd48…`). node-a then started empty and received the two versions. In run A node-b's copy arrived first: node-a installed it, and when node-c joined, all three nodes changed to node-c's copy at version 5. In run B node-c's copy arrived first and stayed; node-b replaced its own copy with node-c's. Both runs used three containers and new volumes (`scripts/week10-conflict-check.sh`, `evidence/week10/conflict-run.txt`), nothing was quarantined, and two later anti-entropy rounds changed nothing. The same scenario passes as a node test and a package test. An equivocation cannot come from an honest node, so I drove it through the node's version book: holding (5, node-c, X) and receiving (5, node-c, Y) returned `ErrEquivocation` in both orders, nothing was fetched, X stayed and the pair was quarantined.

The final run also has racing writes of one name on node-b and node-c, whose outcome depends on timing. node-b's write replaced a file (200), so node-b had already received node-c's version 2 and wrote version 3, which won everywhere by rule 1. An earlier process run ended with node-c's copy for the same reason in reverse; the controlled version 5 test is the evidence for rule 2.

**Docker deployment.** The final acceptance script ran three containers built from one image with Docker Engine 29.9.3 and Compose v5.7.1. Each container had its own volume and reached the others only by service name (`node-a:9444`, `node-b:9443`) on the private bridge. The cleartext lab profile showed one volume per node, a file that kept its SHA-256 after every container was stopped and started, and after `down` and `up`. In the secure profile all three nodes listed the other two as members, and a file uploaded to node-a had the same SHA-256 on all three nodes. When node-a, the seed, stopped, node-b and node-c expired it and still exchanged a new file. node-a then restarted with incarnation 2, was accepted and fetched the file it had missed. A restarted node-b kept its data, no volume held a temporary file, and the logs held no credential strings. Against the same kind of stack, invalid tokens (another key, expired, another audience or issuer, malformed, Basic) got 401 and a reader's upload 403. Another CA, a wrong host name and TLS 1.2 were refused. On node-b's peer listener node-a's certificate and token got 200, while no client certificate, a certificate from another CA or a token for node-c were refused.

The main limitation of the deployment is the base images. Docker Hub could not be reached from my build machine, so I used two local images: the official go1.25.1 linux/amd64 distribution on Ubuntu 24.04 with gcc, and Ubuntu 24.04 for the runtime. The Dockerfile takes both as build arguments. The defaults are still `golang:1.27.3-bookworm` and `debian:bookworm-slim`, and the run set the local images in `.env`. The approved image would change only the toolchain. The ports are published on 127.0.0.1 only, and the deployment runs on one host, so it does not show behaviour across real machines or under network loss.

# 7. Limitations and future work

- Convergence is eventual and assumes that peers eventually communicate, apply the same rule and keep their state. It is not consensus. An enrolled node can still publish false versions of its own files, so the design does not tolerate Byzantine nodes.
- The conflict rule is deterministic but discards a concurrent edit. A conflict archive would keep it. Deletion is not modelled, so a removed file would come back from a peer.
- Events are lost on overflow or restart; anti-entropy makes this a delay, not a loss of data.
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

The supplied wireframes provided the package contracts and their tests, `cmd/devcert`, `cmd/devtoken`, `cmd/probe` and the Compose files. The rest of the Weeks 6 to 10 work was produced with substantial help from AI tools.

- **Claude (Anthropic), used for CW2.** It explained the briefs and wireframe contracts. It wrote most of the code for the TODOs and the node integration, the added package and node tests, and the check scripts in `scripts/`. It ran the Go suites and the Docker Compose runs that produced the transcripts in `evidence/`, and it diagnosed the failures recorded there. It also drafted this report, the evidence records and the implementation log, and revised them after the review.
- **ChatGPT (OpenAI), used for CW1.** The CW1 evidence records state that it was used to explain requirements, troubleshoot Go and Git commands, suggest tests and structure evidence.

No result was typed in by hand. Every number and output quoted in this report comes from a transcript in `evidence/` that a script wrote while it ran, and the review corrections were made by running the tests again, not by editing transcripts. I am responsible for this submission and for explaining the design and the code in the viva.

# Appendix: evidence screenshots

These images show excerpts of the recorded transcripts named in each caption, copied unchanged (Docker build progress lines are omitted). They are not part of the word count.

![Three containers, one per node: service-name aliases and a separate volume each (evidence/week08/compose-run.txt)](../evidence/screenshots/02-week08-three-containers.png){width=100%}

![Stopping and starting the containers keeps the data (evidence/week08/compose-run.txt)](../evidence/screenshots/03-week08-restart-persistence.png){width=100%}

![Invalid credentials and certificate checks on the secure deployment (evidence/week09/compose-secure-run.txt)](../evidence/screenshots/05-week09-credentials-certificates.png){width=100%}

![Conflict run A: node-b's version 5 arrives first, node-c's version 5 wins everywhere (evidence/week10/conflict-run.txt)](../evidence/screenshots/06-week10-conflict-run-A.png){width=100%}

![Conflict run B: the reverse order gives the same result (evidence/week10/conflict-run.txt)](../evidence/screenshots/07-week10-conflict-run-B.png){width=100%}

![Same writer, same version, different content: equivocation in both orders (evidence/week10/conflict-run.txt)](../evidence/screenshots/08-week10-equivocation.png){width=100%}

![Final run: seed stopped, restart with incarnation 2, data kept (evidence/final/acceptance-run.txt)](../evidence/screenshots/10-final-seed-stop-restart.png){width=100%}
