# CW2 evidence record — Week 10

Student number: (to be added)
Week and task: Week 10, Tasks 10.1 to 10.8 (CW2-AT5, CW2-AT6, CW2-AT7); the final matrix is `docs/acceptance-matrix.md`
Immutable tag and full commit hash: `week10` (hash: `git rev-parse week10`)
Date/time and timezone: 2026-12-02, Asia/Karachi (UTC+05:00)
OS, architecture, go version, CGO_ENABLED, C compiler: linux/amd64, go1.24.7, CGO_ENABLED=1, gcc 13.3.0 (build machine)
Docker/Compose versions and image digest where relevant: Container runs: Docker Engine 29.9.3, Compose v5.7.1, with locally built base images because Docker Hub was unreachable (`evidence/final/container-environment.md`).

## Contracts (Task 10.1)

`docs/api-and-protocols.md`, "Week 10": enrolled identities (allow-list, URI SAN), bounds (64 KiB and 32 candidates per announcement, 4096 records and 2 MiB per catalogue, 128 identities), message shapes, durable state files, the (Version, WriterID) order with logical versions only, and the reconciliation steps. `docs/threat-model.md` lists the added threats.

## Exact commands and working directory

From `source/`: smoke, the supplied membership, transfer and syncstate acceptance tests with and without `-race`, the Week 10 node tests with `-race -v`, the full ordinary and `-race -tags acceptance` suites, `go vet`, `gofmt -l` (`test-output.txt`). From a scratch folder: three real secure nodes with default timings, configured like `compose.secure.yaml` on 127.0.0.1 (`local-three-nodes-cluster.txt`).

## Observed output

- Supplied tests: `TestMembershipReplayExpiryRestart`, `TestIdentityAndCapacity`, `TestDeterministicOrdering`, `TestInconsistentVersionRejected`, `TestPlanDownloadsWinnersOnly`, `TestPlanRejectsDuplicateNames`, `TestVerifiedFetchAndTamper`, `TestRejectWrongDestinationAndRedirect` pass, also with `-race`.
- Added package tests: rejected announcements change nothing and do not poison watermarks; lower incarnation is a replay; expiry at exactly the TTL by local time; detached snapshots; restore validation that never lowers a watermark; the same winner for four arrival orders; plan validation (digest, version 0, writer, name) and conflicts reported separately; `NextVersion` overflow; transfer rejects userinfo, fragment, empty host, bad name, size and digest with zero server contact; short, long and lying responses leave the old file and no temporary file; cancellation is bounded and nothing partial is listed; the caller's client is not modified.
- Added node tests (real nodes, generated PKI):
  - three nodes reach full membership from seeds; a file written on node-a reaches node-b and node-c with the same bytes and version record (1, node-a); after node-a (the seed) stops, node-b and node-c expire it and still exchange a new file; node-a restarts with incarnation 2, is accepted and catches up; later anti-entropy rounds fetch nothing more;
  - two isolated nodes write the same name (version 1 each); once connected both keep node-b's bytes (larger writer ID) and stay stable; a later write on node-a gets version 2 and wins on node-b;
  - announcements: same and older sequence 409, another identity 403, 33 candidates 400, over 64 KiB 400; replays for longer than the TTL do not keep the peer live; the next real sequence is accepted; after a restart the old sequence is still 409 and a new incarnation is 200;
  - start-up refuses a corrupt `node.json`, a `node.json` of another node, a missing `node.json` beside other state, zero watermarks and a malformed `versions.json`;
  - corrupt, truncated, extra-byte, no-length-extra, error-status and redirect transfers each fail with the committed file, the version and the folder unchanged; a cancelled transfer returns in under 2 s with the old file kept; the good transfer then installs bytes and version;
  - two remote proposals in both completion orders end with version 5; the second download does not start while the first owns the name; a local write racing a remote version 9 waits and becomes version 10;
  - an equivocation is not fetched, keeps the local file and is quarantined and persisted;
  - restart rules: an unchanged file keeps its version, a file changed while stopped gets a new local version.
- Live run (`local-three-nodes-cluster.txt`): every node listed the other two, each join logged as a direct authenticated announcement; `f1.txt` (`a9fdb3c6…379d`) had the same SHA-256 on all three nodes and record (1, node-a); node-a stopped, node-b and node-c expired it and node-c received `f2.txt` from node-b; `node.json` went from incarnation 1 to 2 across the restart, node-b and node-c listed node-a with incarnation 2, and node-a fetched `f2.txt`. An old announcement (incarnation 1, sequence 1) got 409 and the replay counter rose to 1; node-b's certificate claiming node-c got 403; the peer catalogue refused a client without a certificate (curl exit 56) and a token for another subject (403). Concurrent writes of `same.txt` on node-b and node-c converged on all three to node-c's copy at version 3 (equal versions, larger writer ID), and stayed so after two more rounds with unchanged counters. 20 parallel uploads then SIGTERM to all three: shutdown completed in about 1.1 s on each, no `.tmp-` files, no credential strings in logs.

Pass / fail / not run: pass for the Go suites, the process run and the container run in `evidence/final/acceptance-run.txt` (membership by service name, identical SHA-256 on three containers, a stable conflict decision, stopping and starting the seed with incarnation 2, a restarted node-b keeping its data, no `.tmp-` files in any volume, clean stop in about 1.1 s).

## Interpretation and limits

- Expiry means no acceptable message within the TTL; a partitioned but running peer looks the same as a stopped one.
- Convergence assumes that peers eventually communicate, run the same rule, and persist their state; it is eventual, not immediate, and it is not consensus. An enrolled node can still publish false versions of its own files.
- The conflict rule may discard a concurrent edit. Deletion is not modelled.
- Per-name locking holds one name during its transfer; the 30 s transfer deadline bounds the wait.
- Shutdown takes about 1 s because the HTTP/2 peer listener waits for its GOAWAY exchange; it is bounded by the node timeout.

## Design decision and alternative

Version metadata travels in a JSON catalogue on the mutual-TLS peer listener, not in the gRPC message, because the Protocol Buffers file cannot be regenerated on this machine (no `protoc`) and generated code is never edited by hand. Per-name ownership is held through the transfer (the simple design in the guide); the alternative, a staged download followed by a conditional commit, would shorten the lock but needs a new store API.

## Build environment

Go 1.24.7 with gcc for the process run; the final checks used Go 1.26.8 and Docker (see `evidence/final/container-environment.md`). `go.mod` unchanged this week.

## AI/source acknowledgement

Supplied Week 10 pack (membership, transfer, syncstate contracts and tests); Lamport, "Time, Clocks, and the Ordering of Events in a Distributed System" (1978) for the logical counter; Demers et al., "Epidemic Algorithms for Replicated Database Maintenance" (1987) for anti-entropy; Go `net/http` client and server documentation. I received partial support from AI with this week's work and checked the code and results myself.

No tokens, passwords, real personal data or private keys are in this record.

## Rerun after review: conflict policy at version 5 (commit c3d693e, Go 1.25.1)

Policy: (1) the higher logical version wins; (2) with equal versions the larger writer ID wins (node-c > node-b); (3) the same writer and version with different content is an equivocation.

- Containers (`conflict-run.txt`, `scripts/week10-conflict-check.sh`, new volumes for each run): node-b and node-c each wrote `same.txt` five times while isolated. Both held version 5: node-b `e662176502359ca9…`, node-c `929dbd483c4b69ec…`.
  - Run A, node-b arrives first: node-a installed node-b's version 5, then node-c's version 5 when node-c joined. All three nodes ended with version 5 by node-c, with nothing quarantined and no change in two more rounds.
  - Run B, node-c arrives first: node-a installed node-c's version 5. When node-b joined, node-b replaced its own copy with node-c's. All three nodes ended with version 5 by node-c.
- Go tests (`-v` output at the end of `conflict-run.txt`): `TestWeek10_EqualVersionFiveWriterTieBreakBothOrders` covers the same scenario with real processes, in both orders. `TestEqualVersionFiveTieBreakAndEquivocation` is the planner-level test.
- Equivocation: `TestWeek10_SameWriterSameVersionDifferentContentIsEquivocation`. node-a held (5, node-c, X) and was offered (5, node-c, Y), then the same test ran in the reverse order. Both times the result was `ErrEquivocation`, nothing was fetched, the held copy stayed and one quarantine record was kept.
- Earlier results stay as recorded and agree with the policy. Isolated node-a and node-b at version 1 kept node-b's copy (rule 2). The older process run ended with node-c's copy at equal version 3 (rule 2). The racing writes in the final run ended with version 3 by node-b, because node-b's write came after it had seen node-c's version 2 (rule 1).
