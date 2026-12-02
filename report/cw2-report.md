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

Everything that differs between nodes comes from flags or environment variables, with flags taking precedence. `compose.secure.yaml` starts three containers from one image on a private bridge network. Only the client API is published, and only on 127.0.0.1. Each node gets its own volume and only its own key as a read-only Docker secret. The runtime user is non-root and the root file system is read-only.

# 3. Events and storage

The bus gives each subscriber its own bounded channel, and `Publish` never blocks. If a queue is full the newest event is dropped for that subscriber and counted. I kept the wireframe's drop-newest policy because a slow logger must not slow down uploads; blocking with a deadline would give stronger delivery but would couple every publisher to the slowest consumer. The bus is the only owner of the channels and closes them under the same mutex that guards the non-blocking sends, so a publisher can never send on a closed channel. In the slow-subscriber demonstration the two fast subscribers received 20 of 20 events and the slow one received 4, with 16 drops counted.

Delivery is therefore at most once, and peer notification has the same property: Forward tries each event three times with a 2 s deadline and then drops it. I do not treat events as the source of truth. They trigger an early reconciliation, and the periodic anti-entropy round repairs anything lost (Section 5).

`Store.Put` writes into a temporary file in the same folder, reads at most the declared size plus one byte, checks length and digest, calls `fsync` and renames under the write lock. A reader therefore sees the old file or the new one, never a mixture, and a failed upload leaves nothing behind. `Recover` runs before the node reports ready: it deletes leftover temporary files, skips symbolic links without following them and re-hashes every committed file. The cost is about 0.9 ms per 64 KiB write, mostly the `fsync`. I accepted that cost, because losing an acknowledged file after a crash would be worse.

While testing Week 7 under the race detector I found that a node sometimes failed to stop. Go's HTTP client had opened spare connections that never carried a request, and `Shutdown` waited for them until its deadline. I kept the deadline as the bound and closed the remaining connections, and I kept the failing run as evidence.

# 4. Security

All secure-mode traffic uses TLS 1.3. The client API needs a server certificate trusted through the lab CA and a bearer token; every route except `/healthz` needs `reader` for GET and HEAD and `writer` otherwise. Token validation uses `golang-jwt/v5` with HS256 as the only accepted algorithm, and it requires issuer, audience, `exp` and `nbf`. It also checks the subject and role and caps the token at 8 KiB before parsing. A credential problem gives 401 with `WWW-Authenticate`; a valid token without the role gives 403. In the live run a reader's upload got 403 and the data folder stayed empty, while the writer's upload got 201.

Between nodes the identity is the URI SAN `spiffe://cw2.local/<id>` of a certificate verified against the CA, never a request field. gRPC uses `grpc.Creds` and an interceptor, and `ListFiles` rejects a `requester_id` that differs from the certificate identity. On the peer listener a certificate alone is not authorisation: the caller must be on `PEER_ALLOWLIST` and must also send a reader token whose subject equals its certificate identity. The client side checks the server's identity in `VerifyConnection` before any token is written. Plaintext to the HTTPS port got 400. A client without a certificate, a certificate from another CA and a token for another subject were all refused. Incomplete configuration stops the node before any listener opens, for example a certificate for another node or a missing key.

The main weakness is the shared HS256 key. The key that verifies tokens also signs them, so any node, or anyone who reads `jwt.key`, can mint a writer token. An asymmetric algorithm with a separate issuer would remove this, but the supplied contract fixes HS256. The threat model (`docs/threat-model.md`) records this, the lack of revocation and the lack of rate limiting for repeated 401 responses.

# 5. Membership, transfer and conflicts

Every second a node announces itself to its live members, its candidates and any seed whose identity it knows. An announcement carries the node ID, its peer URL, an incarnation and a sequence. The receiver accepts it only if the ID equals the identity proven by the TLS handshake and the pair (incarnation, sequence) is above the stored watermark for that identity. The incarnation is advanced and synced to disk before the first announcement after each start. Watermarks are written after each acceptance, survive expiry and restarts, and are restored before any listener opens. A replayed announcement gets 409 and does not refresh liveness; a test replays one for longer than the TTL and the peer still expires. Addresses from seeds or other nodes' lists are only candidates. They become members when they announce themselves directly, and a seed is first asked who it is over mutual TLS.

Liveness uses local receive time only. With a 1 s heartbeat and a 4 s TTL, a stopped peer was reported expired 4 to 5 s after its last announcement. Expiry only means that no acceptable message arrived; a partitioned peer looks the same as a stopped one.

Each file has a logical version and a writer ID. A local write takes one more than the highest version this node has observed, a persisted Lamport-style counter (Lamport, 1978). The node never uses wall-clock time for ordering. The higher version wins, then the larger writer ID. Equal writer and version with different content is an equivocation: nothing is installed, the local file is kept and both records are quarantined and reported. A tie-break on the hash would hide a protocol error.

Reconciliation is run by two workers from a bounded queue, fed by events, joins and a 5 s anti-entropy tick (Demers et al., 1987). A worker fetches the peer's versioned catalogue and plans with `syncstate.PlanWithConflicts`. For each winner it takes a per-name lock and re-reads the current version, dropping the proposal if it no longer wins. Only then does it run `transfer.Fetch`, which accepts only https, the member's authenticated host, no redirects and a 30 s deadline, and commits through `Store.Put` with the expected size and digest. The version record is installed after the bytes exist, and a failed transfer leaves both unchanged. Checking only after the download would be too late, because `Store.Put` has already replaced the file. Holding the lock through the transfer is simple but can delay an upload of the same name; the transfer deadline bounds that wait. A staged download with a conditional commit would shorten the lock but needs a new store API.

I moved version metadata to a JSON catalogue on the peer listener instead of extending the gRPC message. Changing the Protocol Buffers file would need regenerated code, which I could not produce on this machine, and generated files must not be edited by hand.

# 6. Testing and evaluation

The final tree passes `go vet`, the ordinary suite, the acceptance suite and both suites under the race detector: 146 tests passed with `-race -tags acceptance` and none failed. These include every supplied contract test and the CW1 tests. I added tests at two levels. Package tests cover arrival-order independence, overflow and truncated or lying transfers with no server contact for rejected requests. Node tests start real processes with keys generated per test. They cover the role and certificate cases, three-node membership with the seed stopped and restarted, deterministic conflicts, and replay across a restart. They also cover corrupt, truncated, redirected and cancelled transfers that keep the old file, two remote proposals completing in both orders, and a local write racing a remote install. A race-detector pass covers only the interleavings that ran.

The live cluster run used three real processes with the Compose variables on 127.0.0.1. A file written on node-a had the same SHA-256 on all three nodes. When node-a stopped, the other two expired it and still exchanged a new file. node-a then returned with incarnation 2, was accepted and caught up. Concurrent writes of one name on node-b and node-c converged everywhere to node-c's copy at version 3, and later rounds fetched nothing. With 20 uploads in flight, all three nodes stopped in about 1.1 s, with no temporary files left and no credential strings in the logs.

The final run (`scripts/final-acceptance.sh`) repeated every Go suite with Go 1.26.8 and then drove three secure containers by service name: membership, the same SHA-256 on all three, the stable conflict result, stopping and starting the seed, a restart that kept its data, and no temporary files in any volume. Docker Hub was not reachable from my machine, so the two base images were built locally from Ubuntu 24.04. The approved Go 1.27 image would only change the toolchain. One earlier run failed a Week 10 node test because of a likely port clash in the test helper. I kept that transcript and changed the helper to use unique ports outside the ephemeral range, and the failure did not come back.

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

# Acknowledgement of assistance

The supplied wireframes provided the package contracts and their tests, `cmd/devcert`, `cmd/devtoken`, `cmd/probe` and the Compose files; I implemented the TODOs and the integration. I received partial support from AI while developing and documenting this work, and I checked the code, the test results and this report myself. The implementation log records the sources used each week.
