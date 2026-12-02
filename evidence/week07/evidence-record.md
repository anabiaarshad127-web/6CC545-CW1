# CW2 evidence record — Week 7

Student number: (to be added)
Week and task: Week 7, Tasks 7.1 to 7.8 (CW2-AT2; cleanup and cancellation support CW2-AT7)
Immutable tag and full commit hash: `week07` (hash: `git rev-parse week07`)
Date/time and timezone: 2026-12-02, Asia/Karachi (UTC+05:00)
OS, architecture, go version, CGO_ENABLED, C compiler: linux/amd64, go1.24.7, CGO_ENABLED=1, gcc 13.3.0 (build machine; see "Build environment")
Docker/Compose versions and image digest where relevant: not used this week

## Storage invariant (Task 7.1)

A successful `Open` returns content and metadata for one committed version. Incomplete writes are never visible or listed. A failed write leaves the previous committed version intact and removes its temporary file. Each storage root has one owning process.

The store owns the root, the index map, the commit lock and temporary-file cleanup. The caller owns the request context, the source reader and the reader returned by `Open`, which it must close. One `sync.RWMutex` protects the index and the final rename; streaming and hashing happen before the lock is taken, so a slow upload never blocks readers.

## Exact commands and working directory

From `source/`:

- `sh scripts/check-cw2.sh smoke`, `go test -tags acceptance ./internal/events ./internal/storage -count=1 -timeout 30s -v`, `go test -race -tags acceptance ./internal/storage -count=1 -timeout 60s`
- `go test -race ./internal/app -run Week07 -count=1 -v`
- `go test -run ^$ -bench . -benchtime 2000x ./internal/storage`
- `go test ./... -count=1 -timeout 60s`, `go test -race ./... -count=1 -timeout 60s`, `go vet ./...`, `gofmt -l .`
- one node with `-data data-a -max-file-bytes 1024`, then the requests in `live-storage.txt`

## Expected behaviour and requirement

CW2-AT2: unsafe names and oversized data fail; concurrent access is race-free; the stored hash equals the source; no partial file is visible.

## Observed output

- Supplied contract tests: `TestPortableNames`, `TestCommitRoundTripAndIsolation`, `TestRejectedWritePreservesCommittedFile`, `TestCancellationAndAbsentFile` and `TestConcurrentSameNameConsistentSnapshot` passed, with and without `-race`, and the smoke test passed. The Week 6 tests still pass.
- Added store tests: a short body, one extra byte, a corrupted body, a reader that fails after 20 bytes, cancellation during the copy, an oversized claim, a negative size and two malformed digests each failed, the previous version read back unchanged every time, and the root held only `notes.txt` afterwards. A zero-byte file stored with digest `e3b0c442…b855`; an empty digest string was refused. Eight unsafe names were rejected by both `Put` and `Open`, and nothing was written outside the root. A reader that opened a 100,000-byte version read all of it while a writer replaced the name. In the stress test 8 writers made 160 replacements of one 64 KiB file and 160 writes of their own files while 8 readers made 400 reads: every read matched one complete version and its metadata, and the index matched the bytes on disk with no temporary files left.
- Node tests: `PUT` then `GET` returned identical bytes and `X-Content-SHA256`; `GET /v1/files` and gRPC `ListFiles` returned the same size and hash; six rejected uploads left no file, no catalogue entry and no event, then one valid upload produced exactly one `file.added`; 20 parallel uploads produced 20 catalogue entries and 20 events.
- Live run (`live-storage.txt`): `hello.txt` (22 bytes) returned 201 with SHA-256 `9d481206…9979`, and `sha256sum` of the downloaded copy gave the same value. `.hidden`, `..%2f..%2fetc%2fpasswd` and `NUL.txt` returned 400 `invalid_file_name`; a 2,048-byte file with a 1,024-byte limit returned 413; a digest of other bytes returned 422 `integrity_failed`; a missing digest header returned 400. The data folder held only `hello.txt`, and only one `file.added` event existed.
- Benchmark: about 0.89 ms per 64 KiB `Put` (73 MB/s), dominated by `fsync`, and about 6 µs per parallel `Open` and read.

Pass / fail / not run and explanation: pass. The race detector ran and reported no races in the executed tests.

## Failure correction

The first full race run failed (`race-run-before-shutdown-fix.txt`): `TestWeek07_ConcurrentUploadsThroughTheNode` reported `HTTP shutdown: context deadline exceeded`. The handlers had finished. Under parallel requests Go's HTTP client dials spare connections that never carry a request, and `http.Server.Shutdown` waits for connections in that state for up to 5 s, longer than the node's 2 s shutdown deadline. I kept the deadline as the bound: when it expires, the node closes the remaining connections, logs it and still stops cleanly. Other shutdown errors are still returned. The next four runs passed.

## Interpretation and limits

- The digest proves that the stored bytes match the digest the client sent. It does not prove who sent them or that the digest itself is trustworthy; Week 9 secures the channel and Week 10 takes expectations from authenticated peer metadata.
- Atomic visibility was tested on Linux. Go does not promise atomic rename on every platform, and on Windows an open reader can block a rename. Rename alone is not crash durability: the file is synced before the rename and the folder after it, but a power-loss test was not done.
- After a restart the file was still on disk but the index was empty, because `Recover` is the Week 8 task. Until then a restart loses the catalogue, not the content.
- A race run shows that no race occurred in the executions tested, not that every interleaving is safe.

## Design decision and alternative

One coarse `RWMutex` for the index and the rename, with all streaming outside it. A lock per file name would let commits of different names proceed in parallel, but commits are a single rename and map update, so the coarse lock costs little, and it makes the "content and metadata from one version" rule easy to reason about. An embedded database would give transactions but would store content in a format other tools cannot read and adds a dependency.

## Build environment

Recorded on a Linux build machine with Go 1.24.7 and gcc, because the approved Go 1.27 toolchain could not be installed there. The repository's `go.mod` and `go.sum` were not changed; the build used a separate module file with dependency versions that Go 1.24 supports. I will repeat the commands with the approved toolchain before submission.

## AI/source acknowledgement

Supplied Week 7 wireframe (storage contract, tests, check script); Go documentation for `os.Rename`, `os.CreateTemp`, `(*os.File).Sync` and `crypto/sha256`. I received partial support from AI with this week's work and checked the code and results myself.

No tokens, passwords, real personal data or private keys are in this record.
