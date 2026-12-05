# Week 10 Evidence Record

**Week:** Week 10, Tasks 10.1 to 10.8 (CW2-AT5, CW2-AT6, CW2-AT7); final matrix in `docs/acceptance-matrix.md`

**Repository URL:** `https://github.com/anabiaarshad127-web/6CC545-CW1.git` (private repository)

**Immutable tags:** `week10` 

**Commit hash:** `week10`: `6d3e5ae382e7570b9e66b421eecd6d93e47c58b9`; the code commit of the final runs is given in `evidence/final/evidence-record.md`

**Go version / OS:** `go1.24.7 linux/amd64`, `CGO_ENABLED=1`, GCC 13.3.0 for the checkpoint suites and process run (2026-12-02, Asia/Karachi). Final and container runs: `go1.25.1 linux/amd64`, Docker Engine 29.9.3, Compose v5.7.1

**Protocol Buffers compiler:** `protoc 36.2` (`v7.36.2` in the generated-file headers), `protoc-gen-go v1.36.6`, `protoc-gen-go-grpc v1.5.1`. Not installed on the CW2 build machine. For that reason, the Week 10 version metadata travels as JSON on the peer listener, and the `.proto` file was not changed.

**Evidence files:** `test-output.txt`, `local-three-nodes-cluster.txt`, `conflict-run.txt`; final integration in `evidence/final/acceptance-run.txt`

## Commands actually executed

From `source/`, on the checkpoint (`test-output.txt`):

```bash
sh scripts/check-cw2.sh smoke
go test -tags acceptance ./internal/membership ./internal/transfer ./internal/syncstate -count=1 -timeout 60s -v
go test -race -tags acceptance ./internal/membership ./internal/transfer ./internal/syncstate -count=1 -timeout 60s
go test -race ./internal/app -run Week10 -count=1 -v
go test ./... -count=1 -timeout 60s
go test -race -tags acceptance ./... -count=1 -timeout 120s
go vet ./...
gofmt -l .
```

Three secure processes (`local-three-nodes-cluster.txt`):

```text
Three nodes with the compose.secure.yaml variables on 127.0.0.1 (default heartbeat and TTL)
GET /v1/membership on each node (reader token)
PUT f1.txt on node-a
sha256sum f1.txt
Stop node-a
PUT f2.txt on node-b
cat data-a/state/node.json
Start node-a
cat data-a/state/node.json
curl ... /v1/peer/announce with an old announcement
curl ... /v1/peer/announce with node-b's certificate claiming node-c
curl ... /v1/peer/catalog without a client certificate
curl ... /v1/peer/catalog with a token for another subject
Concurrent PUT same.txt on node-b and node-c
20 parallel uploads
SIGTERM to all three
find data-* -name ".tmp-*"
grep -c -E "eyJ|Bearer|PRIVATE KEY" node-*.log
```

Conflict runs in containers (`conflict-run.txt`, `bash scripts/week10-conflict-check.sh`, project `cw2-conflict`, new volumes for each run):

```bash
docker compose -p cw2-conflict -f compose.secure.yaml build
docker compose -p cw2-conflict -f compose.secure.yaml down -v
docker compose -p cw2-conflict -f compose.secure.yaml up -d node-b
# Five writes of same.txt, then stop node-b
docker compose -p cw2-conflict -f compose.secure.yaml up -d node-c
# Five writes of same.txt, then stop node-c
docker compose -p cw2-conflict -f compose.secure.yaml up -d node-a
# Run A: start node-b, then node-c
# Run B: start node-c, then node-b
# Two more anti-entropy rounds; inspect decisions in the logs
go test ./internal/app ./internal/syncstate -run 'EqualVersionFive|SameWriterSameVersion' -count=1 -v
```

Final integration (`evidence/final/acceptance-run.txt`, `bash scripts/final-acceptance.sh`): every Go suite, followed by three secure containers from empty volumes:

- Membership checked on each node.
- An upload and a 1 MiB random file.
- `curl` downloads from every node.
- `sha256sum` inside each volume.
- Concurrent writes.
- `docker compose stop node-a`, `start node-a` and `restart node-b`.
- Log search.
- `docker compose stop`, followed by a search for `.tmp-*` in each volume and `down`.

The script then runs the conflict script described above.

## Observed results

### Discovery and communication

- From their seeds (a→b, b→c, c→a), every node listed the other two in `/v1/membership`.
- Each join was logged as a direct authenticated announcement on the mutual-TLS peer listener.
- In the final run, each node showed the other two with their incarnations.

### Stopped or expired peers

- With node-a stopped, node-b and node-c dropped it from their member lists after the 4-second TTL, and their `expired` counter became 1.
- They kept working without the seed: node-b's new file `f2.txt` reached node-c with the same SHA-256.
- Replaying old announcements for longer than the TTL did not keep a peer alive (T).

### A restarted node restores its membership

- `node.json` went from incarnation 1 to 2 across a restart in the process run. In the final run, node-a's incarnation increased by one.
- Node-b and node-c accepted node-a's new incarnation, and node-a fetched `f2.txt`, which it had missed.
- A restarted node-b kept its files and came back with a higher incarnation.
- An old announcement (incarnation 1, sequence 1) returned HTTP 409, and the replay counter increased.

### Missing files are synchronised

Each anti-entropy round (every 5 seconds, and after events and joins) compares a peer's versioned catalogue with the local one and plans a download for every record that is missing locally or that beats the local record.

Node-a, which was stopped while `f2.txt` was written, fetched it after restarting. In the conflict runs, node-a started empty and received `same.txt`. Deletion is not synchronised.

### Diagnostic snapshot

In the final run, `GET /v1/diagnostics` on each node reported two known and available peers, three stored files, its published and dropped event counts, and transfers fetched with zero failures.

After node-a stopped, node-b and node-c reported one peer and `expired` equal to 1. Without a token, the snapshot returned HTTP 401 (`TestFinal_DiagnosticSnapshot` covers the same cases).

### An actual file is transferred

This was checked by content, not metadata. In the final run, `big.bin` (1,048,576 random bytes) was uploaded only to node-a. Each node then fetched it over the authenticated peer channel, checked it and committed it:

- `curl` downloads from all three nodes returned 1,048,576 bytes with the source's SHA-256.
- `sha256sum` and `stat` inside each Docker volume (`/data/files/big.bin`) gave the same size and digest on disk.
- `f1.txt` and the process-run file had the same SHA-256 on all three nodes.

### The transfer protocol refuses bad data

The receiver takes the expected size and digest from the authenticated catalogue and rejects each of the following:

- Corrupt, truncated, extra-byte and redirect responses.
- Error status.
- A wrong destination.

In each case, the committed file, the version and the folder stayed unchanged, and no temporary file was left. A cancelled transfer returned within 2 seconds with the old file kept (T).

### Conflict resolution

The policy has three rules:

1. The higher logical version wins.
2. With equal versions, the larger writer ID wins.
3. The same writer and version with different content is an equivocation, which is quarantined and not fetched.

### The same winner in either arrival order

`conflict-run.txt` gave node-b and node-c version 5 of `same.txt` with different content:

- Run A (node-b arrives first): node-a first installed node-b's copy, then replaced it with node-c's.
- Run B (node-c arrives first): node-b replaced its own copy with node-c's.

Both runs ended with version 5 by node-c on all three nodes, with nothing quarantined and no change after two more rounds.

The tests `TestWeek10_EqualVersionFiveWriterTieBreakBothOrders`, `TestEqualVersionFiveTieBreakAndEquivocation` and `TestWeek10_SameWriterSameVersionDifferentContentIsEquivocation` passed.

In the final run, concurrent writes of `same.txt` on node-b and node-c ended with the same record on all three nodes and stayed stable for two more rounds.

### Failure, recovery and clean shutdown

- With node-a stopped, node-b and node-c continued working, and node-a caught up after it started again.
- After `docker compose stop`, all three nodes logged `shutdown completed in` about 1.1 seconds and `stopped cleanly`.
- No volume held a `.tmp-*` file.
- The logs held zero credential strings.
- In the process run, 20 parallel uploads followed by SIGTERM gave the same result.

## Design decision and alternative

Version metadata travels in a JSON catalogue on the mutual-TLS peer listener, not in the gRPC message, because `protoc` was not available to regenerate the gRPC code and generated code is never edited by hand. The version is a logical (Lamport) counter, not wall-clock time, so a clock difference between containers cannot change the winner.

Per-name ownership is held during a transfer, so a local write and a remote install of the same name cannot interleave. The 30-second transfer deadline bounds the wait. The alternative was a staged download followed by a conditional commit. It would shorten the lock, but it needs a new store API.

Anti-entropy (comparing catalogues every round) was chosen over relying on event notifications alone, because a missed event is then repaired on the next round.

## Remaining limitations

- Expiry means no acceptable message within the TTL. A partitioned but running peer looks the same as a stopped one.
- Convergence is eventual, not consensus. It assumes that peers eventually talk to each other and run the same rule. An enrolled node can still publish false versions of its own files.
- The conflict rule keeps one version and may discard a concurrent edit. Deletion is not modelled.
- Membership is a full list, which suits a three-node lab. A large cluster would need gossip with partial views.
- Shutdown takes about 1 second because the HTTP/2 peer listener waits for its GOAWAY exchange. This is bounded by the node timeout.

## Sources and AI-use disclosure

- Supplied Week 10 pack: membership, transfer and syncstate contracts and tests.
- Lamport (1978), "Time, Clocks, and the Ordering of Events in a Distributed System".
- Demers et al. (1987), "Epidemic Algorithms for Replicated Database Maintenance".
- Go `net/http` client and server documentation.

Generative AI tools helped with parts of this week's code, scripts and wording. I checked every suggestion with the tests above, with the two arrival orders in containers, and by computing SHA-256 myself on the downloaded files and inside the volumes. A reviewer asked for the version-5 case in both orders and for a check of content on disk, and both were added after that feedback.

No tokens, passwords, real personal data or private keys are in this record.