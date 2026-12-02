# CW2 evidence record — final integration

Final tag: `final-cw2` (`git rev-parse final-cw2`). Weekly tags `week06` to `week10` are unchanged; `final-cw1` is unchanged.

- `acceptance-run.txt`: `scripts/final-acceptance.sh` on the code commit "Final checks: test port allocation…" (the final tag adds only this evidence and documentation). Go 1.26.8 with the committed `go.mod`: `go mod verify`, build, ordinary, acceptance and race-plus-acceptance suites, the node tests with `-v`, `go vet`, the supplied race check; then the cleartext and secure Compose files, three secure containers and CW2-AT3 to AT7 by service name. Everything passed.
- `acceptance-run-1-port-flake.txt`: the first run, kept unedited. One Week 10 node test failed in the non-race acceptance suite; see `container-environment.md` for the cause and the fix.
- `go-checks.txt`: the same Go suites on the earlier build machine setup (Go 1.24.7).
- `container-environment.md`: the Docker and Go environment, and the two locally built base images.
- `evidence/week08/compose-run.txt` and `evidence/week09/compose-secure-run.txt`: the weekly container scripts, run on the final code.
- Per-requirement summary: `docs/acceptance-matrix.md`.

Still to do on the approved lab machine, if the module requires it: the same `scripts/final-acceptance.sh` with Go 1.27.x and the official images (remove the `GO_IMAGE` override from `.env`).

No tokens, passwords, real personal data or private keys are in these files.
