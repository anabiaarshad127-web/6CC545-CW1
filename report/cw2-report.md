---
title: "CW2 Technical Report: A Secure Peer-to-Peer File Service in Go"
subtitle: "Distributed Applications and Web Services, Weeks 6 to 10"
---

# 1. Executive summary and evolution from CW1

Coursework One ended with a two-node prototype that reported its health, registered peers, kept a metadata catalogue, exchanged TCP and UDP messages and read another node's catalogue over gRPC. However, it only described files, had no authentication and had never run as more than two processes. The CW1 feedback also exposed a fault I had not tested for: the TCP server handled each connection inside its accept loop, so one idle client delayed every other message for up to the 2 s timeout, and a 600-character message was accepted despite the text limit. Before Week 6 I moved each connection into its own goroutine, limited them to 32, added a first-byte deadline and enforced 1 to 512 bytes of text.

In Coursework Two I have extended the same module and tests into a decentralised file service. Three equal nodes store files atomically, publish events, authenticate every caller and copy files between themselves without a coordinator. The constraints were the supplied wireframe contracts, HS256 tokens, and a build machine that could reach neither Docker Hub nor a Protocol Buffers compiler; I state below where these limit the evidence.

# 2. Components and distributed architecture

![One node and its peers in the secure profile (docs/cw2-architecture.png)](../docs/cw2-architecture.png){width=100%}

Each node remains one process (`cmd/node`), but in the secure profile it runs three listeners: the client API (HTTPS, 8443), gRPC for the CW1 metadata service (9443) and a peer HTTPS listener that requires client certificates (9444). Behind them, `fileService` accepts uploads, `versionBook` assigns logical versions, `storage.Store` owns the bytes under `DATA_DIR/files`, `events.Bus` feeds the consumers, and `cluster` runs membership and reconciliation. Durable state is kept in `DATA_DIR/state`, outside the file root, so the file API cannot serve it.

Every setting is external, with flags taking priority over environment variables and defaults. Following Docker's multi-stage build and Compose guidance (Docker Inc., 2026), `compose.secure.yaml` starts three containers from one image on a private bridge network, each with its own volume and its own certificate supplied as a read-only secret. Only the client API is published, on 127.0.0.1, and the containers run as a non-root user on a read-only file system.

A node validates its configuration and refuses to start if a security setting is missing; it then recovers its store, advances its incarnation and restores its watermarks before opening any listener. Seeds are only first contacts, whereas a `depends_on` order would have made the peers unequal, and the final run continued with the seed stopped. On SIGTERM it stops its workers and listeners within a bounded deadline and logs how long shutdown took. However, this makes start-up the most complex part of the node, because a missing secret, a corrupt state file or a busy port each stops it before it serves anything.

# 3. Indirect communication, concurrency and storage

The event bus gives each subscriber a bounded channel, so `Publish` never blocks. When a queue is full, the newest event is dropped for that subscriber only and counted. I kept the wireframe's drop-newest policy because a slow audit logger should not slow uploads, whereas blocking with a deadline would deliver more events but make every publisher wait for the slowest consumer. Only the bus closes channels, under the mutex that guards the non-blocking sends, which follows Go's rule that a send on a closed channel panics (The Go Authors, 2026). With capacity 4 and 20 events, two fast subscribers received all 20, the slow one received 4, 16 drops were counted, and `Publish` after `Close` returned an error. Delivery is therefore at most once, and peer notification is no stronger: three attempts with a 2 s deadline, then a counted drop. I accepted this because anti-entropy (Section 5) repairs a lost event, although seconds later.

`Store.Put` writes to a temporary file in the same folder, hashes while reading at most the declared size plus one byte, checks length and SHA-256, calls `fsync` and renames under the write lock. Streaming happens outside the lock, so a slow upload does not block readers, while `Open` takes the read lock so that content and metadata come from one version. A lock per name would allow parallel commits, but a commit is only a rename and a map update, so one `RWMutex` was simpler at little cost, and every shared map in the node sits behind a mutex because Go does not prevent unsynchronised access by itself. Unsafe names return 400, the size limit 413 and a wrong digest 422, each leaving the previous version intact; `Recover` removes temporary files and re-hashes committed ones before readiness. A 64 KiB write cost about 0.9 ms, mostly `fsync`, which I accepted rather than risk losing an acknowledged file.

# 4. Security and threat model

The assets are stored files, version records, node keys, the JWT key and membership state. The threat model (`docs/threat-model.md`) covers four boundaries (host to client API, node to node, host to container, process to disk) and the threats of eavesdropping, forged or replayed tokens, impersonated nodes, path traversal, tampered transfers and leaked secrets.

All secure traffic uses TLS 1.3 (Rescorla, 2018). A client must trust the lab CA and send a bearer token in the `Authorization` header (Jones and Hardt, 2012): `/healthz` is public, reads need `reader` and writes need `writer`. Validation with `golang-jwt/v5` accepts only HS256 and requires issuer, audience, subject, role, `exp` and `nbf`, as defined for JWTs (Jones, Bradley and Sakimura, 2015). Credential problems return 401 with `WWW-Authenticate`, whereas a valid token without the role returns 403.

The gRPC service is authenticated and authorised separately. The server requires a client certificate from the lab CA, and an interceptor runs before every call: no verified certificate returns `Unauthenticated`; an identity not on `PEER_ALLOWLIST`, or the node itself, returns `PermissionDenied`; a missing or invalid token returns `Unauthenticated`; and a token whose subject differs from the certificate identity returns `PermissionDenied`. `ListFiles` also rejects a `requester_id` that differs from that identity, and the client refuses a server whose certificate is not the expected peer. These cases pass in `TestWeek09_GRPCRejectsUnauthenticatedCallers`. Identity is the URI SAN `spiffe://cw2.local/<id>`, so no request field can claim it. On reflection, this was the most important change since CW1, which trusted exactly such fields.

Secrets are generated into a 0700 folder ignored by Git and Docker and mounted per service; the node refused to start for five missing settings, and a rogue CA, a wrong host name and TLS 1.2 were refused. However, two weaknesses remain. Tokens carry no identifier that the node records, so a captured client token can be replayed until it expires; the security run shows a second use succeeding. TLS, a 15-minute client lifetime and two-minute peer tokens bound to a certificate reduce, but do not remove, this risk. Second, the shared HS256 key lets anyone who reads `jwt.key` mint a writer token; ES256 with a separate issuer would remove this, but the contract fixed HS256.

# 5. Peer discovery, transfer and synchronisation

Every second, a node announces its ID, peer URL, incarnation and sequence. The receiver accepts it only if the ID equals the identity proven by TLS and (incarnation, sequence) exceeds the stored watermark, so a replayed announcement returns 409. Second-hand addresses stay candidates until their node announces itself directly. An announcement may carry at most 32 candidates and the table holds at most 128 identities, which bounds what a misbehaving peer can add. With a 1 s heartbeat and a 4 s TTL, a stopped peer expired within about 5 s, and a restarted node returned with a higher incarnation. Expired members leave the member list and the diagnostic snapshot, but their watermarks are kept, so an old announcement cannot revive them. However, expiry cannot distinguish a crash from a partition.

Each file carries `(version, writer_id)`; a local write takes one more than the highest version seen, a persisted Lamport counter (Lamport, 1978), so wall-clock time never decides. Peers exchange these records as a JSON catalogue on the mutual-TLS listener, because without `protoc` I could not regenerate the gRPC code.

Missing files are recovered by anti-entropy (Demers et al., 1987). Every 5 s, and after events and joins, a worker compares a peer's catalogue with its own and plans a download for every record it lacks or that beats its own. This is how node-a, restarted after missing `f2.txt`, and an empty node in the conflict run obtained their files. Two workers and a bounded queue limit how many transfers run at once. For each download the worker takes a per-name lock, checks the record still wins, and fetches over mutual TLS with no redirects and a 30 s deadline. The bytes pass through `Store.Put` with the size and SHA-256 from the authenticated catalogue, so a corrupt or truncated response is rejected and the old file kept; the version is recorded only afterwards. Deletion is not synchronised.

Conflicts follow three rules: the higher version wins; equal versions go to the larger writer ID; the same writer and version with different content is an equivocation and is quarantined. I avoided a hash tie-break because it would hide a protocol error.

# 6. Testing, resilience and evidence

All final results come from one commit and toolchain (go1.25.1, `GOTOOLCHAIN=local`). The two mandatory commands passed: `go test ./...` and `go test -race ./...` reported `ok` for all 15 packages with tests, and with `-race -tags acceptance` 152 tests and subtests passed, including every contract and CW1 regression test. The race detector reports only races in the interleavings that ran (The Go Authors, 2026). `go vet`, `gofmt -l` and `go mod verify` were clean, but `staticcheck` could not be installed.

The tests are designed to fail when a control fails: missing, expired, forged and wrong-audience tokens, a reader write, an untrusted CA, a mismatched subject, interrupted uploads, and corrupt, short and redirected transfers.

For diagnosis, `GET /v1/diagnostics` (reader role) returns one snapshot per node: known peers and their availability, stored files and bytes, events published and dropped, peer notifications sent and dropped, transfers fetched and failed, and membership joins, expiries and rejected replays. Structured JSON logs record each event, drop, expiry and failed transfer with its reason. In the final run each node reported two available peers, three files and no failed transfers; after node-a stopped, node-b and node-c reported one peer and one expiry.

A 1 MiB random file uploaded to node-a had the same size and SHA-256 when downloaded from all three nodes and when hashed inside each volume, showing that content moved. node-c's version 5 won in both arrival orders, and every node stopped cleanly in about 1 s, with no temporary files and no credentials in the logs. However, everything ran on one host.

# 7. Critical evaluation and future work

The system meets its goals on a three-node lab: content is verified end to end, every path is authenticated, and losing any one node, including the seed, does not stop the others. However, consistency is only eventual, not consensus. An enrolled but malicious node could publish false versions of its own files, the conflict rule silently discards the losing edit, and a deleted file would return from a peer.

Scalability is limited by announcements to every member each second and full catalogues in every round, so a larger system would need partial-view gossip and incremental catalogues. Operationally, the shared HS256 key and replayable tokens are the main risks, certificates are rotated by hand, and the evidence used locally built base images.

On reflection, these were reasonable trade-offs for a contract-driven prototype, but the system demonstrates mechanisms rather than production readiness. My next steps would be ES256 tokens with a token-ID store, tombstones and a conflict archive, staged downloads to shorten the per-name lock, and tests across separate hosts with injected network loss, which would test the failure modes that one host cannot show.

# References

Demers, A. et al. (1987) 'Epidemic algorithms for replicated database maintenance', *Proceedings of the 6th ACM Symposium on Principles of Distributed Computing*, pp. 1–12.

Docker Inc. (2026) *Docker documentation: multi-stage builds, Compose networking, secrets and health checks*. Available at: https://docs.docker.com/ (Accessed: 4 December 2026).

Jones, M., Bradley, J. and Sakimura, N. (2015) *JSON Web Token (JWT)*. RFC 7519. IETF.

Jones, M. and Hardt, D. (2012) *The OAuth 2.0 Authorization Framework: Bearer Token Usage*. RFC 6750. IETF.

Lamport, L. (1978) 'Time, clocks, and the ordering of events in a distributed system', *Communications of the ACM*, 21(7), pp. 558–565.

Rescorla, E. (2018) *The Transport Layer Security (TLS) Protocol Version 1.3*. RFC 8446. IETF.

The Go Authors (2026) *The Go programming language specification, the Go memory model, the data race detector and package documentation (crypto/tls, net/http, os, sync)*. Available at: https://go.dev/doc/ (Accessed: 4 December 2026).

Supplied module material: CW2 weekly workbooks and wireframe packs for Weeks 6 to 10 and the Final Integration Guide.

# Acknowledgements

Third-party libraries and generated code: `google.golang.org/grpc` v1.75.1, `google.golang.org/protobuf` v1.36.6 and `github.com/golang-jwt/jwt/v5` v5.3.1 (versions pinned in `source/go.mod` and `source/go.sum`); `api/files/v1/files.pb.go` and `files_grpc.pb.go` were generated by `protoc` with `protoc-gen-go` and `protoc-gen-go-grpc` in CW1 and are not edited by hand.

# AI-use declaration

The supplied wireframes provided the package contracts and their tests, `cmd/devcert`, `cmd/devtoken`, `cmd/probe` and the Compose files. For the rest of the Weeks 6 to 10 work I used generative AI tools. They helped me understand the briefs and wireframe contracts, and they helped write parts of the code for the TODOs and the node integration, the added tests, the check scripts in `scripts/`, and drafts of this report, the evidence records and the implementation log. I also used them to work through failing runs. In CW1, generative AI was used to explain requirements, troubleshoot Go and Git commands, suggest tests and structure the evidence, as the CW1 evidence records state.

Every number and output quoted in this report comes from a transcript in `evidence/` that a script wrote while it ran. The corrections after the review came from running the tests again; no transcript was edited by hand. I am responsible for this submission and for explaining the design and the code in the viva.

# Appendix: evidence screenshots

These images show excerpts of the recorded transcripts named in each caption, copied unchanged (Docker build progress lines are omitted). They are not part of the word count.

![Three containers, one per node: service-name aliases and a separate volume each (evidence/week08/compose-run.txt)](../evidence/screenshots/02-week08-three-containers.png){width=100%}

![Stopping and starting the containers keeps the data (evidence/week08/compose-run.txt)](../evidence/screenshots/03-week08-restart-persistence.png){width=100%}

![The node refuses to start when a required security setting is missing (evidence/week09/compose-secure-run.txt)](../evidence/screenshots/12-week09-startup-refusal.png){width=100%}

![Invalid credentials and certificate checks on the secure deployment (evidence/week09/compose-secure-run.txt)](../evidence/screenshots/05-week09-credentials-certificates.png){width=100%}

![Conflict run A: node-b's version 5 arrives first, node-c's version 5 wins everywhere (evidence/week10/conflict-run.txt)](../evidence/screenshots/06-week10-conflict-run-A.png){width=100%}

![Conflict run B: the reverse order gives the same result (evidence/week10/conflict-run.txt)](../evidence/screenshots/07-week10-conflict-run-B.png){width=100%}

![Same writer, same version, different content: equivocation in both orders (evidence/week10/conflict-run.txt)](../evidence/screenshots/08-week10-equivocation.png){width=100%}

![Final run: discovery, rejected requests, the 1 MiB file checked by size and SHA-256 on every node and volume, and the diagnostic snapshot of each node (evidence/final/acceptance-run.txt)](../evidence/screenshots/09-final-membership-transfer.png){width=100%}

![Final run: seed stopped and expired, restart with a higher incarnation, clean stop (evidence/final/acceptance-run.txt)](../evidence/screenshots/10-final-seed-stop-restart.png){width=100%}
