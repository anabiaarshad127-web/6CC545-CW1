# CW2 evidence record — Week 6

Student number: (to be added)
Week and task: Week 6, Tasks 6.1 to 6.8 (CW2-AT1; shutdown supports CW2-AT7; CW1 baseline supports CW2-RT0)
Immutable tag and full commit hash: `week06` (hash: `git rev-parse week06`)
Date/time and timezone: 2026-12-02, Asia/Karachi (UTC+05:00)
OS, architecture, go version, CGO_ENABLED, C compiler: linux/amd64, go1.24.7, CGO_ENABLED=1, gcc 13.3.0 (build machine; see "Build environment")
Docker/Compose versions and image digest where relevant: not used this week

## Exact commands and working directory

From `source/`:

- CW1 baseline before the merge: `go version`, `go env GOOS GOARCH CGO_ENABLED CC GOMOD`, `go mod verify`, `go build ./...`, `go test ./... -count=1 -timeout 60s`, `go vet ./...` (`cw1-baseline.txt`)
- `sh scripts/check-cw2.sh smoke`, then `go test -tags acceptance ./internal/events -count=1 -timeout 30s -v` and `go test -race -tags acceptance ./internal/events -count=1 -timeout 30s`
- `go test -race ./internal/app -run Week06 -count=1 -v`
- `go test ./... -count=1 -timeout 60s`, `go test -race ./... -count=1 -timeout 120s`, `go vet ./...`, `gofmt -l .` (`test-output.txt`)
- `go run ./cmd/eventdemo` (`slow-subscriber-demo.txt`)
- two node processes with `-tcp` and `-notify`, then the `curl` requests in `live-two-nodes.txt`

## Expected behaviour and requirement

CW2-AT1: two subscribers receive a meaningful application event; a slow or cancelled subscriber does not stop the publisher; cancellation and shutdown are safe. CW2-RT0: the CW1 behaviour still works.

## Observed output

- Baseline: `go mod verify` reported all modules verified; build, all CW1 tests and vet passed before any Week 6 file was added.
- Supplied contract tests: all 6 passed (`TestTwoSubscribersAndTopics`, `TestSlowSubscriberDropsNewest`, `TestCancelAndCloseAreIdempotent`, `TestPublishCancelCloseConcurrent`, `TestInvalidEventRejected`, `TestForwardDeliversThenCancels`), with and without `-race`. The smoke test also passed.
- Added tests: fan-out against work sharing (two subscribers each got 10 of 10; two readers of one channel got 10 in total), draining 2 queued events after cancel, 50 rounds of publishing while subscribers join and leave, a peer that never answers (3 attempts per event, 2 drops counted, both events handled in well under 1 s with a 50 ms deadline), and a transient failure that succeeds on retry.
- Node tests: `POST /v1/files` on node A reached both consumers and the Forward worker (`queue_delivered` 3) and arrived on node B as `peer.file.added` with the same ID and origin; nothing came back to node A; an invalid record returned 400 and published nothing; a notification sent three times was published once; with an unreachable peer the request returned at once and `forward_dropped` became 1 after 2 retries.
- Live run (`live-two-nodes.txt`): `../escape.txt` returned 400 `invalid_file_metadata`; `notes.txt` returned 201 with event ID `node-a-…-1`. Node A's audit log and node B's audit log both show the event with the same ID. With node B stopped, registering `later.txt` returned 201 in about 1 ms; after the retry window node A showed `forward_retried` 2 and `forward_dropped` 1. Both nodes logged `stopped cleanly`.
- Slow subscriber (`slow-subscriber-demo.txt`): capacity 4, 20 events. Subscribers A and B received 20 each, the slow subscriber received 4, and 16 drops were counted. Publishing 20 events took about 23 ms, including a 1 ms pause per event. `Publish` after `Close` returned `event bus closed`.

Pass / fail / not run and explanation: pass for all items above. The race detector ran (cgo with gcc) and reported no races in the executed tests.

## Interpretation and limits

- Delivered means "accepted into a queue". The audit and counter consumers processed the events here, but the bus itself does not confirm processing.
- The bus is in memory. Events are lost on a crash, and a subscriber that was not subscribed misses them. Delivery is at most once per subscriber; the dedupe window on the receiver only removes duplicates caused by retries. Week 10 reconciliation compares state, so a missed notification is repaired later.
- The ownership rule: the bus closes channels, and `Publish`, `Cancel` and `Close` share one mutex. `Publish` never blocks under the lock because every send is a `select` with `default`. This is what the race and concurrent-close tests exercise; a race run only shows that no race happened in the executions tested.
- Peer notification uses the CW1 TCP transport in the closed local lab. It is not authenticated. Week 9 moves it to mutual TLS.
- In Week 6, `file.added` means the metadata record was accepted. No file content is stored until Week 7.

## Design decision and alternative

Drop-newest per subscriber, chosen by the wireframe and kept because a full queue then costs the publisher nothing and the other subscribers are unaffected. The alternative of blocking until there is space (with the caller's deadline) would give stronger delivery but lets one slow logger slow down every upload. Disconnecting a slow subscriber was another option; it would hide the loss instead of counting it.

## Failure correction and next action

My first node test expected `queue_delivered` to be 2 for one event. The real value was 3: the Forward worker is also a subscriber. The code was right and the test expectation was wrong, so I corrected the test and documented that the worker counts as a subscriber.

Next: Week 7 storage, with `file.added` published only after the commit.

## Build environment

Recorded on a Linux build machine with Go 1.24.7 and gcc, because the approved Go 1.27 toolchain could not be installed there. The repository's `go.mod` and `go.sum` were not changed; the build used a separate module file with dependency versions that Go 1.24 supports. I will repeat the commands with the approved toolchain before submission.

## AI/source acknowledgement

Supplied Week 6 wireframe (`internal/events` contracts, contract and smoke tests, check script, notice and integration guide); Go memory model and channel documentation. I received partial support from AI with this week's work and checked the code and results myself.

No tokens, passwords, real personal data or private keys are in this record.
