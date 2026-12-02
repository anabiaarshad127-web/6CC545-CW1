# CW2 evidence record: final integration (rerun after review)

Code commit for every final transcript: `c3d693e`. `repository.txt` gives the full hash, the tag `final-cw2` and the repository URL.
Toolchain: `go env GOVERSION` = go1.25.1 on the host and in the build image (`container-environment.md`).

| File | Script | What it shows | Result |
|---|---|---|---|
| `acceptance-run.txt` | `scripts/final-acceptance.sh` | `go mod verify`, build, ordinary, acceptance and race suites, `go vet`; three secure containers: discovery (membership), verified transfer (same SHA-256 on three nodes), racing writes, the seed stopped and the others continuing, restart with incarnation 2, restarted node-b keeps its data, no temporary files, no credentials in logs, clean stop; then the conflict run | All passed; 151 tests and subtests with `-race -tags acceptance`, 0 failed |
| `../week08/compose-run.txt` | `scripts/week08-compose-check.sh` | Three containers of the real node, service-name aliases, one volume per node, test target in the image, a stopped peer, stop/start and down/up keep the file and its SHA-256 | Passed |
| `../week09/compose-secure-run.txt` | `scripts/week09-security-check.sh` | Secure stack: authorised nodes communicate (peers, gRPC over mutual TLS, peer events); unauthorised and invalid credentials (no token, reader upload, forged, expired, wrong audience or issuer, malformed, Basic); certificate validation (no lab CA, rogue CA, wrong host name, TLS 1.2; peer listener without a client certificate, with a rogue certificate, with a token for another identity) | Authorised: 200/201; every negative case refused (401, 403 or handshake failure) |
| `../week10/conflict-run.txt` | `scripts/week10-conflict-check.sh` | node-b and node-c at version 5 with different content, arrival b then c and c then b; equivocation tests | node-c's version 5 wins on all three nodes in both orders; equivocation detected in both orders |
| `../screenshots/*.png` | rendered from the transcripts above | Excerpts copied unchanged | — |
| `go-checks.txt`, `acceptance-run-1-port-flake.txt` | earlier runs | History, kept unedited | — |

Racing writes in `acceptance-run.txt`: node-b's write replaced an existing file (HTTP 200), so node-b had already received node-c's version 2 and wrote version 3; version 3 by node-b won everywhere by the higher-version rule. The equal-version rule is shown by the controlled run in `conflict-run.txt`.

No tokens, passwords, real personal data or private keys are in these files. Tokens were written to a private temporary folder and never printed; `secrets/` was deleted after each run.
