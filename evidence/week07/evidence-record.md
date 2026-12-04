# CW2 evidence record: Week 7, operating-system support and concurrency

| Field | Value |
|---|---|
| Week | Week 7, Tasks 7.1 to 7.8 (CW2-AT2; cleanup and cancellation support CW2-AT7) |
| Repository URL | private repository named in `repository.txt` |
| Immutable tag | `week07` |
| Commit hash | `4a41ddf38ee6b2f22d558b8e16924c9808e31b4e` |
| Go version / OS | go1.24.7 linux/amd64, CGO_ENABLED=1, gcc 13.3.0 (checkpoint run, 2026-12-02, Asia/Karachi). Final rerun: go1.25.1 linux/amd64 (`evidence/final/acceptance-run.txt`) |
| Protocol Buffers compiler | protoc 36.2 (`v7.36.2` in the generated-file headers), protoc-gen-go v1.36.6, protoc-gen-go-grpc v1.5.1. Not installed on the CW2 build machine; nothing was regenerated this week |
| Evidence files | `test-output.txt`, `live-storage.txt`, `race-run-before-shutdown-fix.txt` |

## Commands actually executed

From `source/`, on the checkpoint (`test-output.txt`):

```
sh scripts/check-cw2.sh smoke
go test -tags acceptance ./internal/events ./internal/storage -count=1 -timeout 30s -v
go test -race -tags acceptance ./internal/storage -count=1 -timeout 60s
go test -race ./internal/app -run Week07 -count=1 -v
go test -run ^$ -bench . -benchtime 2000x ./internal/storage
go test ./... -count=1 -timeout 60s
go test -race ./... -count=1 -timeout 60s
go vet ./... && gofmt -l .
```

One node with a 1,024-byte limit (`live-storage.txt`):

```
node -id node-a -http 127.0.0.1:8081 -grpc 127.0.0.1:9091 -data data-a -max-file-bytes 1024
sha256sum hello.txt && wc -c < hello.txt
curl -s -i -X PUT -H "X-Content-SHA256: <sha256 of hello.txt>" --data-binary @hello.txt http://127.0.0.1:8081/v1/files/hello.txt
curl -s -D - http://127.0.0.1:8081/v1/files/hello.txt -o downloaded.txt; sha256sum downloaded.txt
PUT .hidden, ..%2f..%2fetc%2fpasswd, NUL.txt; PUT big.bin (2048 bytes); PUT check.txt with a wrong digest; PUT nohash.txt without a digest
ls -A data-a/files
curl -s "http://127.0.0.1:8081/v1/events?kind=file.added"
kill -INT <node-a>; ls -A data-a/files
```

Final rerun on the submitted code (`evidence/final/acceptance-run.txt`):

```
go test -race -tags acceptance ./internal/events ./internal/storage -count=1 -v
go test -race ./internal/app -run 'Week0[6-9]|Week10' -count=1 -v
go test -race ./... -count=1 -timeout 120s
```

## Observed results

**Concurrent uploads and downloads.**
- In `TestConcurrentSameNameConsistentSnapshot` and my stress test, 8 writers made 160 replacements of one 64 KiB file and 160 writes of their own files, while 8 readers made 400 reads. Every read matched one complete version and its metadata.
- A reader that opened a 100,000-byte version read all of it while a writer replaced the name.
- `TestWeek07_ConcurrentUploadsThroughTheNode`: 20 parallel uploads through the HTTP node produced 20 catalogue entries and 20 events.

**Unsafe names and oversized files are rejected.**
- Eight unsafe names were rejected by both `Put` and `Open`, and nothing was written outside the root.
- In the live run, `.hidden`, `..%2f..%2fetc%2fpasswd` and `NUL.txt` returned 400 `invalid_file_name`.
- A 2,048-byte file with a 1,024-byte limit returned 413.

**Wrong hash rejected.**
- A digest of other bytes returned 422 `integrity_failed`, and a missing digest header returned 400.
- In the tests, a corrupted body and two malformed digests failed.

**Integrity of stored content.** `hello.txt` (22 bytes) returned 201 with SHA-256 `9d481206…9979`. `sha256sum` of the downloaded copy gave the same value. `GET /v1/files` and gRPC `ListFiles` returned the same size and hash.

**Failed or cancelled uploads leave no partial file and no damage.** Each of these failed:
- a short body;
- one extra byte;
- a reader that fails after 20 bytes;
- cancellation during the copy;
- an oversized claim;
- a negative size.

Each time, the previous version read back unchanged, and the root held only `notes.txt` with no temporary file. In the node, six rejected uploads left no file, no catalogue entry and no event, and then one valid upload produced exactly one `file.added`. After the live run, `data-a/files` held only `hello.txt`.

**Race-test results.**
- `go test -race` passed for the storage package, the Week 7 node tests and all packages, at the checkpoint and again in the final rerun.
- The first full race run failed (`race-run-before-shutdown-fix.txt`, kept unedited); see the correction below.

**Benchmark.** About 0.89 ms per 64 KiB `Put` (73 MB/s), dominated by `fsync`, and about 6 µs per parallel `Open` and read.

## Design decision and alternative

**Storage invariant.** A successful `Open` returns content and metadata for one committed version, and incomplete writes are never visible or listed. A failed write leaves the previous version intact and removes its temporary file. Each storage root has one owning process.

**Locking and safe storage.**
- An upload streams into a temporary file in the same folder (`os.CreateTemp`) while SHA-256 is computed, and the size is bounded.
- The file is checked against the declared size and digest, synced, and only then renamed over the final name. The folder is synced afterwards.
- One `sync.RWMutex` protects the index and the final rename. Streaming and hashing happen before the lock is taken, so a slow upload never blocks readers.

**Alternatives.**
- A lock per file name would let commits of different names run in parallel. A commit is only a rename and a map update, though, so the coarse lock costs little and keeps the "content and metadata from one version" rule easy to reason about.
- An embedded database would give transactions, but it would store content in a format other tools cannot read, and it adds a dependency.

**Failure corrected.** The first full race run reported `HTTP shutdown: context deadline exceeded` in `TestWeek07_ConcurrentUploadsThroughTheNode`. Under parallel requests, Go's HTTP client opens spare connections that never carry a request, and `http.Server.Shutdown` waits for them for up to 5 s, which is longer than the node's 2 s shutdown deadline. I kept the deadline as the bound. When it expires, the node closes the remaining connections, logs it and still stops cleanly; other shutdown errors are still returned. The next four runs passed.

## Remaining limitations

- The digest proves that the stored bytes match the digest the client sent. It does not prove who sent them. Week 9 secures the channel, and Week 10 takes the expected digest from authenticated peer metadata.
- Atomic visibility was tested on Linux only. On Windows an open reader can block a rename. A power-loss test was not done.
- At the Week 7 checkpoint, a restart kept the files but not the index, because recovery was the Week 8 task.
- A race run shows that no race occurred in the executions tested, not that every interleaving is safe.

## Sources and AI-use disclosure

- Supplied Week 7 wireframe: storage contract, tests and check script.
- Go documentation for `os.Rename`, `os.CreateTemp`, `(*os.File).Sync`, `crypto/sha256` and `sync.RWMutex`.

Generative AI tools helped with parts of this week's code and wording. I checked every suggestion by running the tests and live requests above, comparing digests with `sha256sum`, and reading the race-detector output. The shutdown problem above was diagnosed from the failed run, not assumed.

No tokens, passwords, real personal data or private keys are in this record.
