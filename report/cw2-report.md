---
title: "CW2 Technical Report: A Secure Peer-to-Peer File Service in Go"
subtitle: "Distributed Applications and Web Services, Weeks 6 to 10"
---

# 1. Executive summary and evolution from CW1

The problem was to turn the CW1 node into a decentralised file service. Three equal nodes should store files safely, tell each other about changes, authenticate every caller and copy files between themselves without a coordinator.

At the end of CW1 a node could report its health, register peers, keep a metadata catalogue, exchange TCP and UDP messages and read another node's catalogue over gRPC. It described files but did not store them, and it had no authentication. The CW1 feedback also showed that one idle TCP client could block the server. I fixed that before Week 6 with one goroutine per connection, a cap of 32 and a first-byte deadline.

The final system keeps the same module and tests and adds four things:

- an event bus;
- verified atomic storage;
- a Docker deployment of three nodes;
- TLS 1.3 with JWT roles and mutual TLS between nodes, together with membership, verified transfer and a deterministic conflict rule.

The main constraints were the supplied wireframe contracts, HS256 for tokens, and a build machine that could not reach Docker Hub or regenerate Protocol Buffers code.

# 2. Components and distributed architecture

![One node and its peers in the secure profile (docs/cw2-architecture.png)](../docs/cw2-architecture.png){width=100%}

Each node is one process (`cmd/node`) with three listeners in the secure profile:

- the client API (HTTPS, port 8443);
- gRPC for the CW1 metadata service (9443);
- a peer HTTPS listener that requires client certificates (9444).

Behind them:

- `fileService` accepts uploads;
- `versionBook` gives each file a logical version;
- `storage.Store` owns the bytes under `DATA_DIR/files`;
- `events.Bus` feeds an audit logger, a counter and the peer Forward worker;
- the `cluster` component runs membership and reconciliation.

Durable state (`node.json`, versions, replay watermarks) lives in `DATA_DIR/state`, outside the store root, so the file API cannot serve it.

All settings come from outside, with flags first, then environment, then defaults: identity, listeners, advertised addresses, data folder, seeds, allow-list and secret paths. `compose.secure.yaml` starts three containers from one multi-stage image on a private bridge network. Each container has its own volume and its own certificate, delivered as a read-only Docker secret. Only the client API is published, and only on 127.0.0.1. The containers run as a non-root user on a read-only root file system with a health check.

Lifecycle:

1. On start, a node validates its configuration and refuses to run if any security setting is missing.
2. It recovers its store, advances and syncs its incarnation, and restores its watermarks.
3. Only then does it open its listeners and report ready.
4. On SIGTERM it stops its workers and listeners within a bounded deadline.

Seeds are only first contacts. Once a node has announced itself directly, the seed has no special role, and the final run kept working with the seed stopped. I chose seeds over a fixed `depends_on` order because equal peers must tolerate any start order.

# 3. Indirect communication, concurrency and storage

The bus gives each subscriber its own bounded channel, and `Publish` never blocks. When a queue is full, the newest event is dropped for that subscriber only and counted. I kept the wireframe's drop-newest policy so that a slow logger cannot slow down uploads. Blocking with a deadline would deliver more, but every publisher would then wait for the slowest consumer.

Only the bus closes channels, under the same mutex that guards the non-blocking sends, so no send can reach a closed channel. In the demonstration with capacity 4 and 20 events, two fast subscribers received 20 each and the slow one received 4, with 16 drops counted. `Publish` after `Close` returned an error instead of panicking. Delivery is therefore at most once per subscriber, and peer notification works the same way: three attempts with a 2 s deadline, then a counted drop. Events only trigger an early reconciliation, and the periodic anti-entropy round repairs anything lost (Section 5).

`Store.Put` writes a temporary file in the same folder. It reads at most the declared size plus one byte while hashing, checks the length and SHA-256, calls `fsync`, and renames under the write lock. Streaming and hashing happen outside the lock, so a slow upload never blocks readers. `Open` takes the read lock, so content and metadata always come from one version. The other choice was a lock per name: it would allow parallel commits, but a commit is only a rename and a map update, so one `RWMutex` costs little and is easier to reason about.

Names are validated against a portable set, and the size limit gives 413. A digest that does not match gives 422 and leaves the previous version and no temporary file. `Recover` runs before readiness: it deletes leftover temporary files, skips symbolic links and re-hashes committed files. A 64 KiB write cost about 0.9 ms, mostly in `fsync`, which I accepted rather than risk losing an acknowledged file.

# 4. Security and threat model

The assets are stored files, version records, node private keys, the JWT key and the membership state. The threat model (`docs/threat-model.md`) covers four trust boundaries:

- host to client API;
- node to node;
- host to container;
- process to disk.

The main threats are eavesdropping, forged or replayed tokens, impersonated nodes, path traversal, tampered transfers and leaked secrets.

All secure traffic uses TLS 1.3. Clients must trust the lab CA and present a bearer token:

- `/healthz` is public;
- `GET` and `HEAD` need `reader`;
- writes need `writer`.

Validation uses `golang-jwt/v5`. It accepts only HS256, requires issuer, audience, `exp` and `nbf`, checks subject and role, and caps the token at 8 KiB. A credential problem gives 401 with `WWW-Authenticate`, and a valid token without the role gives 403. Credentials are short-lived: `devtoken` issues client tokens for at most 15 minutes, and each node signs its own two-minute reader token for peer calls, which limits the value of a stolen token.

Between nodes, identity is the URI SAN `spiffe://cw2.local/<id>` of a certificate verified against the CA, so no request field can claim it. A certificate alone is not enough. The caller must also be on `PEER_ALLOWLIST` and send a token whose subject equals that identity, and gRPC rejects a `requester_id` that differs from it. The client checks the server identity before writing any token. I rejected trusting `node_id` fields, the Week 8 closed-lab design, because any process on the network could claim them.

Secrets are generated by `devcert` into a 0700 folder that Git and Docker ignore, mounted per service as read-only secrets, and never printed. The CA key is never mounted. If any required setting is missing, the node exits before opening a port; the container run showed this for five settings. Hostname and CA checks are real: a rogue CA, a wrong host name and TLS 1.2 were all refused, and `InsecureSkipVerify` is used nowhere.

The residual risk is the shared HS256 key: any node, or anyone who can read `jwt.key`, can mint a writer token. ES256 with a separate issuer would remove this, but the contract fixes HS256. There is also no revocation and no rate limit for repeated 401 responses.

# 5. Peer discovery, transfer and synchronisation

Every second a node announces its ID, peer URL, incarnation and sequence to its members, its candidates and its known seeds. The receiver accepts an announcement only if two things hold:

- the ID equals the identity proven by the TLS handshake;
- the pair (incarnation, sequence) is above the stored watermark for that identity.

A replay gets 409 and does not count as a sign of life. Addresses learnt second-hand stay candidates until their node announces itself directly. Liveness uses local receive time: with a 1 s heartbeat and a 4 s TTL, a stopped peer expired within about 5 s. A restarted node comes back with a higher incarnation, which its peers accept. Expiry cannot tell a partition from a crash.

Each file carries `(version, writer_id)`. A local write takes one more than the highest version seen, a persisted Lamport counter (Lamport, 1978), so wall-clock time never decides. Peers exchange these records in a JSON catalogue on the mutual-TLS listener. I chose JSON rather than gRPC because `protoc` was not available to regenerate code that must not be edited by hand.

Two workers reconcile from a bounded queue fed by events, joins and a 5 s anti-entropy tick (Demers et al., 1987). For each record a peer wins, a worker takes a per-name lock and checks again that the record still wins. Only then does it fetch the file over mutual TLS: https only, the member's authenticated host, no redirects and a 30 s deadline. The bytes go through `Store.Put` with the size and SHA-256 from the authenticated catalogue, so a corrupt, truncated or oversized response is rejected and the old file stays. The version record is written only after the bytes are in place.

The conflict policy has three rules:

1. The higher version wins.
2. With equal versions, the larger writer ID wins.
3. The same writer and version with different content is an equivocation, which is quarantined, not fetched.

The hash never picks a winner, because that would hide a protocol error. The alternative, a staged download with a conditional commit, would shorten the lock but needs a new store API.

# 6. Testing, resilience and evidence

All final results come from one commit and one toolchain, go1.25.1 with `GOTOOLCHAIN=local`, on the host and in the build image. Ordinary, acceptance and race suites all passed. With `-race -tags acceptance`, 151 tests and subtests passed and none failed, including every supplied contract test and all CW1 regression tests. `go vet`, `gofmt -l` and `go mod verify` reported nothing. Static analysis is limited to `go vet`, because `staticcheck` could not be installed.

The tests are designed to fail when a control fails, not only to pass on the happy path:

- Security tests send no token, expired, forged and wrong-audience tokens, a reader write, an untrusted CA, a non-enrolled certificate and a mismatched subject, and each must be refused.
- Storage tests break uploads in several ways (short, long, corrupt, failing, cancelled, oversized) and require the previous version to survive.
- Transfer tests serve corrupt, short, long and redirected responses.

The container runs show the system working as a whole. A 1 MiB random file uploaded only to node-a had the same size and SHA-256 when downloaded from all three nodes and when hashed inside each Docker volume, which proves that content moved, not just metadata. With node-a stopped, node-b and node-c expired it and still exchanged a new file. node-a rejoined with a higher incarnation and fetched what it had missed.

For conflicts, node-b and node-c each reached version 5 of one file while isolated. Arriving at node-a in either order, node-c's copy won on all three nodes and stayed stable. Equivocation was quarantined in both orders.

On shutdown, every node stopped cleanly in about 1 s with no temporary files left, and the logs held no credentials.

A race run covers only the interleavings that happened, and every run was on one host.

# 7. Critical evaluation and future work

The system meets its goals on a three-node lab. Content is verified end to end, every network path is authenticated, and failure of any one node, including the seed, does not stop the others.

Consistency is eventual and depends on peers eventually talking and applying the same rule. It is not consensus. An enrolled but malicious node can still publish false versions of its own files, and the conflict rule silently drops the losing concurrent edit. Deletion is not modelled, so a removed file would return from a peer.

Scalability is limited by full-membership announcements every second and by full catalogues in every anti-entropy round. These costs grow with nodes and files, so a larger system would need gossip with partial views and digest-based or incremental catalogues.

Operationally:

- the shared HS256 key is a single point of compromise;
- certificates expire after 48 hours and are rotated by hand;
- the evidence used locally built base images.

These were deliberate trade-offs for a contract-driven prototype. Realistic next steps are ES256 tokens from a separate issuer, tombstones and a conflict archive, staged downloads to shorten the per-name lock, and tests across separate hosts with injected network loss.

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
