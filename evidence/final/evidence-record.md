# CW2 evidence record: final integration

| Field | Value |
|---|---|
| Week | Final integration after Week 10 (CW2-RT0, CW2-AT1 to CW2-AT7) |
| Repository URL | private repository named in `repository.txt` |
| Immutable tag | `final-cw2` |
| Commit hash | code commit of every transcript below: `5be9dcb516e41da19d82a342a612ce937393559e`. the commits after it, up to `final-cw2`, change only these transcripts and the documents written from them (no file under `source/`, `scripts/`, the Dockerfile or the Compose files) |
| Go version / OS | go1.25.1 linux/amd64, `GOTOOLCHAIN=local`, CGO_ENABLED=1, gcc 13.3, on the host and in the build image; Docker Engine 29.9.3, Compose v5.7.1 (`container-environment.md`) |
| Protocol Buffers compiler | protoc 36.2 (`v7.36.2` in the generated-file headers), protoc-gen-go v1.36.6, protoc-gen-go-grpc v1.5.1; generated in CW1 and not regenerated |
| Date | 2026-12-04, Asia/Karachi (UTC+05:00) |

## Commands actually executed

From the submission root, with `secrets/` absent and removed after each run:

```
bash scripts/week08-compose-check.sh   > evidence/week08/compose-run.txt 2>&1
bash scripts/week09-security-check.sh  > evidence/week09/compose-secure-run.txt 2>&1
bash scripts/final-acceptance.sh       > evidence/final/acceptance-run.txt 2>&1   # also runs scripts/week10-conflict-check.sh > evidence/week10/conflict-run.txt
```

`final-acceptance.sh` runs these from `source/`:

```
go version; go env GOVERSION GOTOOLCHAIN; go mod verify; go build ./...
go test ./... ; go test -tags acceptance ./... ; go test -race -tags acceptance ./... -v (counted)
go test -race ./internal/app -run 'Week0[6-9]|Week10' -v ; go test -race ./...
go test -race -tags acceptance ./internal/events ./internal/storage -v ; go run ./cmd/eventdemo
go vet ./... ; gofmt -l . ; sh scripts/check-cw2.sh race
```

It then runs the secure Compose stack from empty volumes:
- discovery;
- security checks;
- an upload and a 1 MiB transfer checked through the API and on disk;
- concurrent writes;
- seed stop and start;
- restart of node-b;
- the log search;
- clean stop and a search for partial files.

## Observed results

| Requirement | Result | Where |
|---|---|---|
| Build, ordinary tests, acceptance tests, race tests, race with acceptance | `go test ./...` and `go test -race ./...`: ok for all 15 packages with tests; with `-race -tags acceptance -v`: 152 tests and subtests passed, 0 failed, 0 skipped | `acceptance-run.txt`, Go checks |
| Static analysis, formatting, dependencies | `go vet` no findings; `gofmt -l` no files; `go mod verify` all modules verified. `staticcheck` could not be installed (module proxy blocked) | same |
| Three healthy nodes | three containers healthy, each with its own ID, volume and certificate | `acceptance-run.txt`, `../week08/compose-run.txt`, `../week09/compose-secure-run.txt` |
| Authorised requests succeed, unauthorised rejected | writer `PUT` 201, reader `GET` 200; no token 401; reader `PUT` 403; plaintext 400; six invalid tokens 401; rogue CA, wrong host name, TLS 1.2 refused; peer listener refused no or foreign client certificate and a mismatched token | `acceptance-run.txt`, `../week09/compose-secure-run.txt` |
| Start-up refused without security settings | five settings, each exit 1 or 2 with a message naming it | `../week09/compose-secure-run.txt` |
| Storage and events | Week 6 and 7 suites with `-race -v` passed; `eventdemo`: 20/20/4 received, 16 drops counted; node-b received node-a's event over the peer listener | `acceptance-run.txt`, `../week09/compose-secure-run.txt` |
| Peer discovery | each node listed the other two at incarnation 1 | `acceptance-run.txt` |
| Actual file transfer and hash | `big.bin`, 1,048,576 random bytes uploaded to node-a only: same size and SHA-256 downloaded from all three nodes and computed inside all three volumes | `acceptance-run.txt` |
| Conflict resolution | version 5 by node-b and node-c in both arrival orders: node-c's copy won on all three, stable, nothing quarantined; equivocation quarantined in both orders; concurrent writes in the final run ended with the same record on all three nodes and stayed stable | `../week10/conflict-run.txt`, `acceptance-run.txt` |
| One node stops, the others continue | node-a stopped: node-b and node-c dropped it (`expired 1`) and exchanged `f2.txt` | `acceptance-run.txt` |
| Restart and recovery | node-a came back with incarnation 2, was accepted, and fetched `f2.txt`; node-b restarted with incarnation 2 and kept all files | `acceptance-run.txt` |
| Observability | `GET /v1/diagnostics` on every node: 2 known and available peers, 3 files, events published and dropped (0), transfers fetched and failed (0); after node-a stopped: 1 peer, `expired` 1; no token 401 | `acceptance-run.txt` |
| Bearer-token replay (limitation) | the same valid reader token used twice is accepted twice; documented in the threat model | `../week09/compose-secure-run.txt` |
| Clean shutdown | all three logged `shutdown completed` in about 1.05 s and `stopped cleanly`; no `.tmp-*` file in any volume; 0 credential strings in the logs | `acceptance-run.txt` |

The images in `../screenshots/` are excerpts of these transcripts, rendered without edits. `go-checks.txt` and `acceptance-run-1-port-flake.txt` are earlier runs kept unedited as history; the flake was a test-port clash that was fixed before these runs.

## Design decision and alternative

The final checks are scripts, not manual steps, so every transcript is complete and repeatable, and each run starts from empty volumes and new certificates. The alternative, recording screenshots by hand, would be quicker but cannot show that the same commit produced every result.

## Remaining limitations

All nodes ran on one host with locally built base images, so the runs say nothing about separate machines or real network loss. A pass means that no failure was seen in these runs; the race detector covers only the interleavings that happened.

## Sources and AI-use disclosure

Supplied CW2 final integration guide and check script. Generative AI tools helped write the scripts and this record. Every value above was copied from the transcripts after the runs, and no transcript was edited.

No tokens, passwords, real personal data or private keys are in these files.
