# CW2 evidence record — final integration

Final tag: `final-cw2` (`git rev-parse final-cw2`). Weekly tags `week06` to `week10` are unchanged; `final-cw1` is unchanged.

- `go-checks.txt`: `go mod verify`, build, ordinary, acceptance, race and race-plus-acceptance suites, `go vet`, `gofmt`, and a check that no key material is tracked, all from the final tree.
- `acceptance-run.txt`: written by `scripts/final-acceptance.sh` on a machine with the approved Go toolchain and Docker. Not yet run (no Docker daemon on the build machine).
- Per-requirement summary: `docs/acceptance-matrix.md`. Live process transcripts are in `evidence/week08` to `evidence/week10`.

Environment of the recorded runs: Linux amd64, Go 1.24.7, gcc 13.3.0, CGO_ENABLED=1.

No tokens, passwords, real personal data or private keys are in these files.
