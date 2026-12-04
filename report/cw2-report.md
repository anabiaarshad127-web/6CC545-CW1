---
title: "CW2 Technical Report: A Secure Peer-to-Peer File Service in Go"
subtitle: "Distributed Applications and Web Services, Weeks 6 to 10"
---

# 1. Executive summary and evolution from CW1

Coursework One ended with a two-node prototype that could report its health, register peers, keep a metadata catalogue, exchange TCP and UDP messages and read another node's catalogue over gRPC. However, it only described files and did not store them, it had no authentication, and it had never run as more than two processes on one machine. The CW1 feedback also exposed a weakness I had not tested for: one idle TCP client could block the server. I corrected this before Week 6 by giving each connection its own goroutine, limiting them to 32 and adding a first-byte deadline.

In Coursework Two I have extended the same module and tests into a decentralised file service. Three equal nodes store files atomically, publish events, authenticate every caller and copy files between themselves without a coordinator. The main constraints were the supplied wireframe contracts, HS256 tokens, and a build machine that could reach neither Docker Hub nor a Protocol Buffers compiler. These constraints shaped several decisions discussed below, and I have tried to state where they limit what the evidence can show.

# 2. Components and distributed architecture

![One node and its peers in the secure profile (docs/cw2-architecture.png)](../docs/cw2-architecture.png){width=100%}

Each node remains one process (`cmd/node`), but in the secure profile it now runs three listeners: the client API (HTTPS, port 8443), gRPC for the CW1 metadata service (9443) and a peer HTTPS listener that requires client certificates (9444). Behind these, `fileService` accepts uploads, `versionBook` assigns logical versions, `storage.Store` owns the bytes under `DATA_DIR/files`, `events.Bus` feeds the consumers, and the `cluster` component runs membership and reconciliation. Durable state is kept in `DATA_DIR/state`, outside the file root, so that the file API cannot serve it.

I have kept every setting external, with flags taking priority over environment variables and defaults. `compose.secure.yaml` starts three containers from one multi-stage image on a private bridge network, each with its own volume and its own certificate supplied as a read-only Docker secret. Only the client API is published, and only on 127.0.0.1, while the containers run as a non-root user on a read-only file system.

The lifecycle follows a fixed order. A node validates its configuration and refuses to start if a security setting is missing. It then recovers its store, advances its incarnation and restores its watermarks, and only after that opens its listeners and reports ready. Seeds are used only as first contacts, whereas a `depends_on` start order would have made the peers unequal. Thus, the final run continued with the seed stopped. However, this ordering makes start-up the most complex part of the node, because a missing secret, a corrupt state file or a busy port each stops it before it serves anything.

# 3. Indirect communication, concurrency and storage

I have implemented the event bus with a bounded channel for each subscriber, so `Publish` never blocks. When a queue is full, the newest event is dropped for that subscriber only and counted. I kept the wireframe's drop-newest policy because a slow audit logger should not slow down uploads, whereas blocking with a deadline would deliver more events but make every publisher wait for the slowest consumer. Only the bus closes the channels, under the same mutex that guards the non-blocking sends. In the demonstration with capacity 4 and 20 events, two fast subscribers received all 20, the slow one received 4, 16 drops were counted, and `Publish` after `Close` returned an error instead of panicking. However, delivery is therefore at most once, and peer notification is no stronger: three attempts with a 2 s deadline, then a counted drop. I accepted this because the anti-entropy round in Section 5 repairs a lost event, although it does so seconds later.

`Store.Put` writes to a temporary file in the same folder, hashes the data while reading at most the declared size plus one byte, checks the length and SHA-256, calls `fsync` and renames the file under the write lock. Streaming happens outside the lock, so a slow upload does not block readers, while `Open` takes the read lock so that content and metadata always come from one version. A lock for each file name would allow parallel commits, but a commit is only a rename and a map update, so I judged that one `RWMutex` was simpler to reason about at little cost.

Names are checked against a portable set, the size limit returns 413, and a wrong digest returns 422 while leaving the previous version intact. `Recover` removes leftover temporary files, skips symbolic links and re-hashes committed files before the node reports ready. A 64 KiB write cost about 0.9 ms, mostly in `fsync`. I accepted that cost rather than risk losing a file that had already been acknowledged.

# 4. Security and threat model

The assets are the stored files, version records, node private keys, the JWT key and membership state. The threat model (`docs/threat-model.md`) defines four trust boundaries: host to client API, node to node, host to container, and process to disk. The main threats across them are eavesdropping, forged or replayed tokens, impersonated nodes, path traversal, tampered transfers and leaked secrets.

I have applied TLS 1.3 to all secure traffic. A client must trust the lab CA and present a bearer token: `/healthz` is public, reads need `reader` and writes need `writer`. Validation with `golang-jwt/v5` accepts only HS256, requires issuer, audience, `exp` and `nbf`, checks subject and role, and limits tokens to 8 KiB. Credential problems return 401 with `WWW-Authenticate`, whereas a valid token without the role returns 403. Credentials are also short-lived: client tokens last at most 15 minutes, and each node signs its own two-minute token for peer calls.

Between nodes, identity is the URI SAN `spiffe://cw2.local/<id>` of a certificate verified against the CA, so no field in a request can claim it. A certificate alone is not sufficient, because the caller must also appear on `PEER_ALLOWLIST` and send a token whose subject matches that identity, and gRPC rejects a mismatched `requester_id`. I rejected trusting `node_id` fields, which was the Week 8 closed-lab design, because any process on the network could have claimed them. On reflection, this binding of identity to certificates was the most important change since CW1, because CW1 trusted exactly the kind of request field that an attacker controls.

Secrets are generated by `devcert` into a 0700 folder that Git and Docker ignore, mounted per service as read-only secrets and never printed, and the CA key is never mounted. The node refused to start for each of five missing settings, and a rogue CA, a wrong host name and TLS 1.2 were all refused. However, the most important risk remains. Because HS256 uses one shared key, any node, or anyone who can read `jwt.key`, can create a writer token. ES256 with a separate issuer would remove this, but the supplied contract fixed HS256. There is also no revocation and no rate limit on repeated 401 responses.

# 5. Peer discovery, transfer and synchronisation

Every second, a node announces its ID, peer URL, incarnation and sequence to its members, candidates and known seeds. The receiver accepts an announcement only if the ID equals the identity proven by the TLS handshake and the pair (incarnation, sequence) is above the stored watermark, so a replay returns 409 and does not count as a sign of life. Addresses learnt second-hand remain candidates until their node announces itself directly. Liveness uses local receive time, and with a 1 s heartbeat and a 4 s TTL a stopped peer expired within about 5 s. A restarted node returns with a higher incarnation. However, expiry cannot distinguish a crashed peer from a partitioned one.

Each file carries `(version, writer_id)`. A local write takes one more than the highest version seen, which works as a persisted Lamport counter (Lamport, 1978), so wall-clock time never decides the order. Peers exchange these records as a JSON catalogue on the mutual-TLS listener. I would have preferred to extend the gRPC contract, but without `protoc` I could not regenerate code that must not be edited by hand.

Two workers reconcile from a bounded queue fed by events, joins and a 5 s anti-entropy round (Demers et al., 1987). For each record that a peer wins, a worker takes a per-name lock, checks again that the record still wins, and then fetches the file over mutual TLS with no redirects, the member's authenticated host and a 30 s deadline. The bytes pass through `Store.Put` with the size and SHA-256 from the authenticated catalogue, so a corrupt, truncated or oversized response is rejected and the old file remains. The version record is written only after the bytes are in place.

The conflict rule is that the higher version wins, equal versions are decided by the larger writer ID, and the same writer and version with different content is treated as an equivocation and quarantined. I deliberately did not use the hash as a tie-break, because that would hide a protocol error. A staged download followed by a conditional commit would shorten the lock, but it would require a new store API.

# 6. Testing, resilience and evidence

All final results come from one commit and one toolchain, go1.25.1 with `GOTOOLCHAIN=local`, on the host and in the build image. With `-race -tags acceptance`, 151 tests and subtests passed and none failed, including every supplied contract test and all CW1 regression tests. `go vet`, `gofmt -l` and `go mod verify` reported no problems. However, `staticcheck` could not be installed, so static analysis was limited to `go vet`.

I designed the tests to fail when a control fails, not only to pass on the expected path. The security tests send missing, expired, forged and wrong-audience tokens, a reader write, an untrusted CA, a non-enrolled certificate and a mismatched subject. The storage tests interrupt uploads in several ways, including short, long, corrupt and cancelled bodies, and require the previous version to survive. The transfer tests serve corrupt, short, long and redirected responses.

The container runs show the system working as a whole. A 1 MiB random file uploaded only to node-a had the same size and SHA-256 when downloaded from all three nodes and when hashed inside each Docker volume, which shows that content moved and not only metadata. With node-a stopped, node-b and node-c expired it and still exchanged a new file, and node-a rejoined with a higher incarnation and fetched the file it had missed. When node-b and node-c each reached version 5 of one file while isolated, node-c's copy won on all three nodes in both arrival orders. On shutdown, every node stopped cleanly in about 1 s, with no temporary files and no credentials in the logs. However, all of this ran on one host, and a race-detector pass covers only the interleavings that occurred.

# 7. Critical evaluation and future work

The system meets its goals on a three-node lab. Content is verified end to end, every network path is authenticated, and the failure of any one node, including the seed, does not stop the others. However, consistency is only eventual and depends on peers eventually communicating and applying the same rule, so it is not consensus. An enrolled but malicious node could still publish false versions of its own files, the conflict rule silently discards the losing concurrent edit, and deletion is not modelled, so a removed file would return from a peer.

Scalability is also limited. Announcements every second to every member and full catalogues in every round grow with the number of nodes and files, so a larger system would need gossip with partial views and incremental catalogues. Operationally, the shared HS256 key is a single point of compromise, certificates expire after 48 hours and are rotated by hand, and the evidence was produced with locally built base images.

On reflection, these were reasonable trade-offs for a contract-driven prototype, but they mean the system demonstrates the mechanisms rather than production readiness. My next steps would be ES256 tokens from a separate issuer, tombstones and a conflict archive, staged downloads to shorten the per-name lock, and tests across separate hosts with injected network loss.

# References

Demers, A. et al. (1987) 'Epidemic algorithms for replicated database maintenance', *Proceedings of the 6th ACM Symposium on Principles of Distributed Computing*, pp. 1–12.

Jones, M., Bradley, J. and Sakimura, N. (2015) *JSON Web Token (JWT)*. RFC 7519. IETF.

Jones, M. and Hardt, D. (2012) *The OAuth 2.0 Authorization Framework: Bearer Token Usage*. RFC 6750. IETF.

Lamport, L. (1978) 'Time, clocks, and the ordering of events in a distributed system', *Communications of the ACM*, 21(7), pp. 558–565.

Rescorla, E. (2018) *The Transport Layer Security (TLS) Protocol Version 1.3*. RFC 8446. IETF.

Docker Inc. (2026) *Docker documentation: multi-stage builds, Compose networking, secrets and health checks*. Available at: https://docs.docker.com/ (Accessed: 4 December 2026).

The Go Authors (2026) *Go documentation: crypto/tls, net/http, os, sync and the race detector*. Available at: https://go.dev/doc/ (Accessed: 2 December 2026).

Supplied module material: CW2 weekly workbooks and wireframe packs for Weeks 6 to 10 and the Final Integration Guide.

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

![Final run: discovery, rejected requests and the 1 MiB file checked by size and SHA-256 on every node and volume (evidence/final/acceptance-run.txt)](../evidence/screenshots/09-final-membership-transfer.png){width=100%}

![Final run: seed stopped and expired, restart with a higher incarnation, clean stop (evidence/final/acceptance-run.txt)](../evidence/screenshots/10-final-seed-stop-restart.png){width=100%}
