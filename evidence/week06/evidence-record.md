# CW2 evidence record: Week 6, indirect communication

| Field | Value |
|---|---|
| Week | Week 6, Tasks 6.1 to 6.8 (CW2-AT1; shutdown supports CW2-AT7; the CW1 baseline supports CW2-RT0) |
| Repository URL | private repository named in `repository.txt` |
| Immutable tag | `week06` |
| Commit hash | `dfa02b897a51f904a8f3fd41080dbf42bddcdb5e` |
| Go version / OS | go1.24.7 linux/amd64, CGO_ENABLED=1, gcc 13.3.0 (checkpoint run, 2026-12-02, Asia/Karachi). Final rerun: go1.25.1 linux/amd64 (`evidence/final/acceptance-run.txt`) |
| Protocol Buffers compiler | protoc 36.2 (shown as `v7.36.2` in the headers of the CW1 generated files), protoc-gen-go v1.36.6, protoc-gen-go-grpc v1.5.1. `protoc` was not installed on the CW2 build machine and the generated files were not regenerated this week |
| Evidence files | `cw1-baseline.txt`, `test-output.txt`, `slow-subscriber-demo.txt`, `live-two-nodes.txt` |

## Commands actually executed

From `source/`, before the Week 6 merge (`cw1-baseline.txt`):

```
go version
go env GOOS GOARCH CGO_ENABLED CC GOMOD
go mod verify
go build ./...
go test ./... -count=1 -timeout 60s
go vet ./...
```

From `source/`, on the checkpoint (`test-output.txt`):

```
sh scripts/check-cw2.sh smoke
go test -tags acceptance ./internal/events -count=1 -timeout 30s -v
go test -race -tags acceptance ./internal/events -count=1 -timeout 30s
go test -race ./internal/app -run Week06 -count=1 -v
go test ./... -count=1 -timeout 60s
go test -race ./... -count=1 -timeout 120s
go vet ./... && gofmt -l .
go run ./cmd/eventdemo                       # slow-subscriber-demo.txt
```

Two node processes (`live-two-nodes.txt`):

```
node -id node-b -http 127.0.0.1:8082 -tcp 127.0.0.1:7002 -notify 127.0.0.1:7001
node -id node-a -http 127.0.0.1:8081 -tcp 127.0.0.1:7001 -notify 127.0.0.1:7002
curl -s -i -X POST http://127.0.0.1:8081/v1/files -H "Content-Type: application/json" --data '{"name":"../escape.txt",...}'
curl -s -i -X POST http://127.0.0.1:8081/v1/files -H "Content-Type: application/json" --data '{"name":"notes.txt",...}'
curl -s http://127.0.0.1:8081/v1/events
curl -s http://127.0.0.1:8082/v1/events
kill -INT <node-b>, then POST later.txt to node-a
curl -s "http://127.0.0.1:8081/v1/events?kind=file.added"
kill -INT <node-a>
```

Final rerun on the submitted code (`evidence/final/acceptance-run.txt`, `scripts/final-acceptance.sh`):

```
go test -race -tags acceptance ./internal/events ./internal/storage -count=1 -v
go test -race ./internal/app -run 'Week0[6-9]|Week10' -count=1 -v
go run ./cmd/eventdemo
```

## Observed results

**Event schema.** `events.Event{ID, Kind, Origin, Name}`. Each field holds at most 256 bytes, and an event carries metadata only, never file content, tokens or keys. The kinds the node publishes are `file.added`, `peer.file.added`, `file.synced` and `peer.joined`. `docs/api-and-protocols.md`, "Week 6", gives the full contract.

**Two subscribers receive the same event.**
- The supplied test `TestTwoSubscribersAndTopics` passed, with and without `-race`.
- My test `TestWeek06_FanOutIsNotWorkSharing` gave each of two subscribers all 10 of 10 events. Two readers of one channel received 10 events in total, which shows that fan-out is not work sharing.
- In the node, `POST /v1/files` on node-a reached both consumers and the Forward worker (`queue_delivered` 3). It arrived on node-b as `peer.file.added` with the same ID and origin.
- In the live run, node-a's and node-b's audit logs both show the `notes.txt` event with the same ID.

**A slow subscriber does not block the publisher.** `slow-subscriber-demo.txt` used queue capacity 4 and 20 events:
- subscribers A and B received 20 each;
- the slow subscriber received 4;
- 16 drops were counted;
- publishing took about 23 ms.

The final rerun gave the same counts (publish time 22 ms). `TestSlowSubscriberDropsNewest` passed.

**Cancellation and shutdown are safe.** These tests passed, also under the race detector:
- `TestCancelAndCloseAreIdempotent` and `TestPublishCancelCloseConcurrent`;
- `TestWeek06_DrainAfterCancel`: the 2 queued events could still be read after cancel;
- `TestWeek06_PublishWhileSubscribersJoinAndLeave`: 50 rounds.

`Publish` after `Close` returned `event bus closed`, and both live nodes logged `stopped cleanly`.

**When a subscriber cannot receive an event**, the event is dropped for that subscriber only and counted. The publisher and the other subscribers are not affected. For a peer that does not answer, the Forward worker tries 3 times and then drops the event and counts it:
- `TestWeek06_ForwardFailedPeerIsRetriedThenDropped`: 2 drops, both events handled within a 50 ms deadline.
- Live run with node-b stopped: `later.txt` returned 201 in about 1 ms, and node-a then showed `forward_retried` 2 and `forward_dropped` 1.

**Input validation.**
- `../escape.txt` returned 400 `invalid_file_metadata` and published nothing.
- A notification sent three times was published once (receiver dedupe window).

**Regression.** The CW1 baseline passed before the merge:
- `go mod verify` reported all modules verified;
- build, all CW1 tests and `go vet` passed.

After the merge, every suite passed with `-race`, and `go vet` and `gofmt -l` reported nothing.

## Design decision and alternative

The bus uses drop-newest per subscriber. A full queue then costs the publisher nothing, and the other subscribers are unaffected. Every send is a `select` with `default`, so `Publish` never blocks under the bus mutex, and `Publish`, `Cancel` and `Close` share that one mutex.

Two alternatives were considered:
- Blocking until there is space (with the caller's deadline) would give stronger delivery, but one slow logger would then slow every upload.
- Disconnecting a slow subscriber would hide the loss instead of counting it.

**Failure corrected.** My first node test expected `queue_delivered` 2 for one event, but the real value was 3 because the Forward worker is also a subscriber. The code was right and the test was wrong, so I corrected the test and documented that the worker counts as a subscriber.

## Remaining limitations

- "Delivered" means accepted into a queue. The bus does not confirm that a consumer processed the event.
- The bus is in memory, and delivery is at most once per subscriber. Events are lost on a crash, and a subscriber that was not yet subscribed misses them. Week 10 reconciliation compares state, so a missed notification is repaired later.
- Peer notification in Week 6 used the CW1 TCP transport without authentication. Week 9 moved it to mutual TLS.
- A race run shows that no race happened in the executions tested, not that every interleaving is safe.
- In Week 6, `file.added` meant that the metadata record was accepted. File content is stored from Week 7.

## Sources and AI-use disclosure

- Supplied Week 6 wireframe: `internal/events` contracts, contract and smoke tests, check script, notice and integration guide.
- Go memory model and channel documentation (go.dev/ref/mem, go.dev/ref/spec#Select_statements).

Generative AI tools helped with parts of this week's code and wording. I checked every suggestion by running the tests and commands listed above and by reading the transcripts. The wrong `queue_delivered` expectation above was found that way.

No tokens, passwords, real personal data or private keys are in this record.
