# Final Integration Evidence Record

**## Week**

Final integration after Week 10 (CW2-RT0, CW2-AT1 to CW2-AT7)

**## Repository URL**

`https://github.com/anabiaarshad127-web/6CC545-CW1.git` (private repository).

**## Immutable tag**

`final-cw2`.

**## Commit hash**

`5be9dcb516e41da19d82a342a612ce937393559e` (the code commit used for every transcript below). The commits after it, up to `final-cw2`, change only these transcripts and the documents written from them. No file under `source/`, `scripts/`, the Dockerfile or the Compose files was changed.

**## Recorded final acceptance environment**

Go `go1.25.1 linux/amd64`, `GOTOOLCHAIN=local`, `CGO_ENABLED=1`, GCC 13.3; Docker Engine 29.9.3, Compose v5.7.1 (`container-environment.md`). This is the environment recorded in `acceptance-run.txt`.

**## Current review environment (2026-12-05)**

Go 1.27.1 `darwin/arm64`, `CGO_ENABLED=1`, verified on the current macOS host. The historical acceptance tests have not been rerun in this environment.

**## Protocol Buffers compiler**

`protoc 36.2` (`v7.36.2` in the generated-file headers), `protoc-gen-go v1.36.6`, `protoc-gen-go-grpc v1.5.1`; generated in CW1 and not regenerated.

**## Date**

2026-12-04, Asia/Karachi (UTC+05:00).

**## Commands actually executed**

The following commands were executed from the submission root, with `secrets/` absent and removed after each run:

```bash
bash scripts/week08-compose-check.sh > evidence/week08/compose-run.txt 2>&1
bash scripts/week09-security-check.sh > evidence/week09/compose-secure-run.txt 2>&1
bash scripts/final-acceptance.sh > evidence/final/acceptance-run.txt 2>&1
```

The final acceptance script also runs:

```bash
scripts/week10-conflict-check.sh > evidence/week10/conflict-run.txt
```

`final-acceptance.sh` runs the following commands from `source/`:

```bash
go version
go env GOVERSION GOTOOLCHAIN
go mod verify
go build ./...
go test ./...
go test -tags acceptance ./...
go test -race -tags acceptance ./... -v
go test -race ./internal/app -run 'Week0[6-9]|Week10' -v
go test -race ./...
go test -race -tags acceptance ./internal/events ./internal/storage -v
go run ./cmd/eventdemo
go vet ./...
gofmt -l .
sh scripts/check-cw2.sh race
```

It then runs the secure Compose stack from empty volumes and performs:

- Peer discovery.
- Security checks.
- An upload and a 1 MiB transfer, checked through the API and on disk.
- Concurrent writes.
- Seed stop and start.
- Restart of node-b.
- Log search.
- Clean stop and a search for partial files.

**## Observed results**

**Build, ordinary tests, acceptance tests and race tests**

`go test ./...` and `go test -race ./...` returned `ok` for all 15 packages with tests. The race-enabled acceptance run with `-race -tags acceptance -v` passed 152 tests and subtests, with zero failures and zero skipped tests.

**Static analysis, formatting and dependencies**

`go vet ./...` reported no findings. `gofmt -l .` returned no files. `go mod verify` reported that all modules were verified. `staticcheck` could not be installed because the module proxy was blocked.

**Three healthy nodes**

Three containers became healthy. Each had its own ID, volume and certificate.

Evidence: `acceptance-run.txt`, `../week08/compose-run.txt` and `../week09/compose-secure-run.txt`.

**Authorised requests succeed and unauthorised requests are rejected**

The writer `PUT` returned HTTP 201 and the reader `GET` returned HTTP 200. Requests without a token returned HTTP 401. A reader `PUT` returned HTTP 403, and plaintext returned HTTP 400. Six invalid tokens returned HTTP 401. The rogue CA, wrong host name and TLS 1.2 were refused. The peer listener refused requests without a client certificate, with a foreign client certificate, and with a mismatched token.

Evidence: `acceptance-run.txt` and `../week09/compose-secure-run.txt`.

**Start-up refused without security settings**

Five settings were tested. Each test exited with status 1 or 2 and a message naming the missing setting.

Evidence: `../week09/compose-secure-run.txt`.

**Storage and events**

The Week 6 and Week 7 suites with `-race -v` passed. `eventdemo` reported 20/20/4 received and 16 drops counted. Node-b received node-a's event over the peer listener.

Evidence: `acceptance-run.txt` and `../week09/compose-secure-run.txt`.

**Peer discovery**

Each node listed the other two at incarnation 1.

Evidence: `acceptance-run.txt`.

**Actual file transfer and hash**

`big.bin`, containing 1,048,576 random bytes, was uploaded to node-a only. The same size and SHA-256 were returned by downloads from all three nodes and computed inside all three volumes.

Evidence: `acceptance-run.txt`.

**Conflict resolution**

Version 5 by node-b and node-c was tested in both arrival orders. Node-c's copy won on all three nodes and remained stable, with nothing quarantined. Equivocation was quarantined in both orders. Concurrent writes in the final run ended with the same record on all three nodes and remained stable.

Evidence: `../week10/conflict-run.txt` and `acceptance-run.txt`.

**One node stops while the others continue**

Node-a was stopped. Node-b and node-c dropped it (`expired 1`) and exchanged `f2.txt`.

Evidence: `acceptance-run.txt`.

**Restart and recovery**

Node-a returned with incarnation 2, was accepted by the other nodes and fetched `f2.txt`. Node-b restarted with incarnation 2 and kept all its files.

Evidence: `acceptance-run.txt`.

**Observability**

`GET /v1/diagnostics` on every node reported two known and available peers, three files, events published and dropped (zero), and transfers fetched and failed (zero). After node-a stopped, node-b and node-c reported one peer and `expired 1`. A request without a token returned HTTP 401.

Evidence: `acceptance-run.txt`.

**Bearer-token replay limitation**

The same valid reader token was accepted twice. This limitation is documented in the threat model.

Evidence: `../week09/compose-secure-run.txt`.

**Clean shutdown**

All three nodes logged `shutdown completed` in about 1.05 seconds and `stopped cleanly`. No `.tmp-*` file was found in any volume, and zero credential strings were found in the logs.

Evidence: `acceptance-run.txt`.

The images in `../screenshots/` are excerpts of these transcripts, rendered without edits. `go-checks.txt` and `acceptance-run-1-port-flake.txt` are earlier runs kept unedited as history. The test-port clash recorded in the earlier run was fixed before the final runs.

**## Design decision and alternative**

The final checks are scripts rather than manual steps, so every transcript is complete and repeatable, and each run starts from empty volumes and new certificates.

The alternative, recording screenshots by hand, would be quicker but cannot show that the same commit produced every result.

**## Remaining limitations**

All nodes ran on one host with locally built base images, so the runs do not demonstrate operation across separate machines or under real network loss. A passing result means that no failure was seen in these runs. The race detector covers only the interleavings that occurred during testing.

**## Sources and AI-use disclosure**

Sources included the supplied CW2 final integration guide and check script.

Every value above was copied from the transcripts after the runs, and no transcript was edited.

No tokens, passwords, real personal data or private keys are in these files.