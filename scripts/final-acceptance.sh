#!/usr/bin/env bash
# Final CW2 acceptance run (CW2-RT0, CW2-AT1..AT7) from ONE commit, on a
# machine with the approved Go toolchain and Docker. Run from the submission
# root. Writes evidence/final/acceptance-run.txt. Synthetic data only; new
# credentials go to a private secrets/ folder that Git ignores; tokens stay in
# a private temp folder and are never printed.
set -uo pipefail
cd "$(dirname "$0")/.."
out=evidence/final/acceptance-run.txt
mkdir -p evidence/final
exec > >(tee "$out") 2>&1
step() { printf '\n$ %s\n' "$*"; }
C="docker compose -f compose.secure.yaml"
echo "Date: $(date -u +%Y-%m-%dT%H:%M:%SZ)  Commit: $(git rev-parse HEAD)  Tag(s): $(git tag --points-at HEAD | tr '\n' ' ')"
test -z "$(git status --porcelain -- . ':(exclude)evidence')" && echo "working tree clean outside evidence/ (the transcripts being written)" || { echo "WARNING: uncommitted changes outside evidence/:"; git status --porcelain -- . ':(exclude)evidence'; }

echo; echo "################ Go checks (CW2-RT0, AT1, AT2, AT4-AT7 package and node tests)"
cd source
TMPV=$(mktemp); trap 'rm -f "$TMPV"' EXIT
step go version; go version
step "go env GOVERSION GOTOOLCHAIN"; go env GOVERSION GOTOOLCHAIN | tr '\n' ' '; echo; grep -E '^(go|toolchain) ' go.mod
step go env GOOS GOARCH CGO_ENABLED CC; go env GOOS GOARCH CGO_ENABLED CC | tr '\n' ' '; echo
step go mod verify; go mod verify
step go build ./...; go build ./... && echo ok
step "go test ./... -count=1 -timeout 60s"; go test ./... -count=1 -timeout 60s 2>&1 | grep -E '^(ok|FAIL|---|panic)'
step "go test -tags acceptance ./... -count=1 -timeout 60s"; go test -tags acceptance ./... -count=1 -timeout 60s 2>&1 | grep -E '^(ok|FAIL|---|panic)'
step "go test -race -tags acceptance ./... -count=1 -timeout 120s -v   # package lines, then the count of tests and subtests"; go test -race -tags acceptance ./... -count=1 -timeout 120s -v > "$TMPV" 2>&1; grep -E '^(ok|FAIL|panic|WARNING: DATA RACE)' "$TMPV"; echo "tests and subtests: $(grep -c -- '--- PASS' "$TMPV") passed, $(grep -c -- '--- FAIL' "$TMPV") failed, $(grep -c -- '--- SKIP' "$TMPV") skipped"
step "go test -race ./internal/app -run 'Week0[6-9]|Week10' -count=1 -v"; go test -race ./internal/app -run 'Week0[6-9]|Week10' -count=1 -v 2>&1 | grep -E '^\s*(--- |ok|FAIL)'
step "go test -race ./... -count=1 -timeout 120s"; go test -race ./... -count=1 -timeout 120s 2>&1 | grep -E '^(ok|FAIL|---|panic|WARNING: DATA RACE)'
step "go test -race -tags acceptance ./internal/events ./internal/storage -count=1 -v   # Week 6 bus, Week 7 store"; go test -race -tags acceptance ./internal/events ./internal/storage -count=1 -v 2>&1 | grep -E '^\s*(--- |ok|FAIL)'
step "go run ./cmd/eventdemo   # Week 6: two fast subscribers and one that never reads"; go run ./cmd/eventdemo
step "go vet ./...   # static analysis (staticcheck could not be installed here: the Go module proxy is blocked)"; go vet ./... && echo "(no findings)"
step "gofmt -l .   # empty output = every file formatted"; out=$(gofmt -l .); [ -z "$out" ] && echo "(no unformatted files)" || echo "$out"
step "sh scripts/check-cw2.sh race"; sh scripts/check-cw2.sh race 2>&1 | grep -E '^(ok|FAIL)'
cd ..

echo; echo "################ CW2-AT3: Compose configurations"
step docker compose version; docker compose version
RUNTIME_IMAGE=$(grep -E '^RUNTIME_IMAGE=' .env 2>/dev/null | cut -d= -f2); GI=$(grep -E '^GO_IMAGE=' .env 2>/dev/null | cut -d= -f2)
for i in "${GI:-golang:1.27.3-bookworm}" "${RUNTIME_IMAGE:-debian:bookworm-slim}"; do echo "base image $i $(docker image inspect --format '{{if .RepoDigests}}{{index .RepoDigests 0}}{{else}}{{.Id}} (local){{end}}' "$i" 2>/dev/null)"; done
docker run --rm "${GI:-golang:1.27.3-bookworm}" go env GOVERSION | sed 's/^/Go in the build image: /'
step "docker compose config --quiet   # cleartext lab profile"; docker compose config --quiet && echo valid
if [ -e secrets ]; then echo "secrets/ exists: move it away (devcert never overwrites) and rerun"; exit 1; fi
# devcert sets the modes the non-root containers need; the private parent
# folder (0700) protects the files on the host.
step "(cd source && go run ./cmd/devcert -out ../secrets)"; (cd source && go run ./cmd/devcert -out ../secrets); chmod 700 secrets
umask 077
tmp=$(mktemp -d); trap 'rm -rf "$tmp" "$TMPV"' EXIT
for r in reader writer; do (cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role $r -sub student -ttl 15m) > "$tmp/$r"; printf 'Authorization: Bearer %s\n' "$(cat "$tmp/$r")" > "$tmp/h$r"; done
echo "(reader and writer tokens issued into a private temp folder; not printed)"
step "$C config --quiet"; $C config --quiet && echo valid
step "docker compose down; $C down -v   # empty volumes, as on a fresh checkout"; docker compose down >/dev/null 2>&1; $C down -v >/dev/null 2>&1; docker volume ls -q | grep -c "^cw2-secure_" | sed "s/^/cw2-secure volumes left: /"
step "$C up --build -d"; $C up --build -d
healthy() { [ "$($C ps --format '{{.Health}}' | grep -c '^healthy$')" -eq "$1" ]; }
wait_healthy() { for _ in $(seq 1 60); do healthy "$1" && { echo "ok: $1 healthy"; return 0; }; sleep 2; done; echo "FAILED: not healthy"; $C ps; return 1; }
wait_healthy 3
step "$C ps"; $C ps --format 'table {{.Service}}\t{{.State}}\t{{.Health}}\t{{.Ports}}'
CA="--cacert secrets/ca.crt"; R="-H @$tmp/hreader"; W="-H @$tmp/hwriter"
port() { case $1 in a) echo 8441;; b) echo 8442;; c) echo 8443;; esac; }
mem() { curl -s $CA $R https://localhost:$(port $1)/v1/membership | python3 -c 'import json,sys; v=json.load(sys.stdin); print("node-'$1'", "incarnation", v["incarnation"], "ttl", v["ttl"], "members", [(m["id"], m["incarnation"]) for m in v["members"]], "expired", v["stats"]["expired"])'; }
syncv() { curl -s $CA $R https://localhost:$(port $1)/v1/sync | python3 -c 'import json,sys; v=json.load(sys.stdin); print("node-'$1'", [(f["name"], f["version"], f["writer_id"], f["sha256"][:12]) for f in v["files"]], "quarantine", len(v["quarantine"]))'; }
diag() { curl -s $CA $R https://localhost:$(port $1)/v1/diagnostics | python3 -c 'import json,sys; v=json.load(sys.stdin); p=v["peers"]; print("node-'$1'", "peers known", p["known"], "available", p["available"], [(x["id"], x["available"]) for x in p["list"]], "| files", v["files"]["stored"], "| events published", v["events"]["published"], "dropped", v["events"]["dropped"], "| transfers fetched", v["transfers"]["fetched"], "failed", v["transfers"]["failed"], "| expired", v["membership"]["expired"])'; }
put() { h=$( (sha256sum "$3" 2>/dev/null || shasum -a 256 "$3") | cut -c1-64); curl -s -o /dev/null -w "PUT $2 on node-$1 -> %{http_code}\n" $CA $W -X PUT -H "X-Content-SHA256: $h" --data-binary @"$3" https://localhost:$(port $1)/v1/files/$2; }
sum() { curl -s $CA $R https://localhost:$(port $1)/v1/files/$2 | (sha256sum 2>/dev/null || shasum -a 256) | cut -c1-64; }

echo; echo "################ CW2-AT4: security positive and negative"
step "plaintext"; curl -s -i http://localhost:8441/healthz | head -1
step "no token"; curl -s -o /dev/null -w '%{http_code}\n' $CA https://localhost:8441/v1/files
printf 'final acceptance file\n' > "$tmp/f1"
step "reader PUT (403)"; curl -s -o /dev/null -w '%{http_code}\n' $CA $R -X PUT -H "X-Content-SHA256: $( (sha256sum "$tmp/f1" 2>/dev/null || shasum -a 256 "$tmp/f1") | cut -c1-64)" --data-binary @"$tmp/f1" https://localhost:8441/v1/files/f1.txt
step "peer listener from inside node-a without a client certificate (must fail)"; $C exec -T node-a /app/probe -url https://node-b:9444/v1/peer/hello -ca /run/secrets/ca.crt; echo "probe exit $?"

echo; echo "################ CW2-AT5: membership"
echo "(volumes were empty at the start of this run; version numbers come from each node's Lamport clock, so they can jump by more than one)"
sleep 5; for x in a b c; do mem $x; done

echo; echo "################ CW2-AT6: verified transfer and conflict decisions"
step "upload on node-a"; put a f1.txt "$tmp/f1"; sleep 8
for x in a b c; do echo "node-$x f1.txt $(sum $x f1.txt)"; done; echo "expected  $( (sha256sum "$tmp/f1" 2>/dev/null || shasum -a 256 "$tmp/f1") | cut -c1-64)"
step "real transfer: 1 MiB of random bytes uploaded on node-a, read back from every node and from every volume on disk"
head -c 1048576 /dev/urandom > "$tmp/big"; put a big.bin "$tmp/big"; sleep 10
echo "expected  size $(wc -c < "$tmp/big") sha256 $( (sha256sum "$tmp/big" 2>/dev/null || shasum -a 256 "$tmp/big") | cut -c1-64)"
for x in a b c; do curl -s $CA $R https://localhost:$(port $x)/v1/files/big.bin -o "$tmp/got-$x"; echo "node-$x API size $(wc -c < "$tmp/got-$x") sha256 $( (sha256sum "$tmp/got-$x" 2>/dev/null || shasum -a 256 "$tmp/got-$x") | cut -c1-64)"; done
GI0=$(grep -E '^GO_IMAGE=' .env 2>/dev/null | cut -d= -f2); GI0=${GI0:-golang:1.27.3-bookworm}
for v in a b c; do echo "volume cw2-secure_data-$v on disk: $(docker run --rm -v cw2-secure_data-$v:/d:ro "$GI0" sh -c 'stat -c %s /d/files/big.bin; sha256sum /d/files/big.bin' | tr '\n' ' ')"; done
printf 'copy from node-b\n' > "$tmp/cb"; printf 'copy from node-c\n' > "$tmp/cc"
step "concurrent writes of same.txt on node-b and node-c"; put b same.txt "$tmp/cb" & pb=$!; put c same.txt "$tmp/cc" & pc=$!
wait "$pb" "$pc"   # explicit PIDs: a bare wait would also wait for the tee above
sleep 12
for x in a b c; do syncv $x; done
step "again after two anti-entropy rounds (stable)"; sleep 10; for x in a b c; do syncv $x; done
step "diagnostic snapshot on every node (GET /v1/diagnostics, reader token)"; for x in a b c; do diag $x; done
step "diagnostics without a token"; curl -s -o /dev/null -w '%{http_code}\n' $CA https://localhost:8441/v1/diagnostics

echo; echo "################ CW2-AT5/AT7: stop the seed, continue, restart with a new incarnation"
step "$C stop node-a"; $C stop node-a; sleep 6
for x in b c; do mem $x; done
for x in b c; do diag $x; done
printf 'written while node-a is stopped\n' > "$tmp/f2"; put b f2.txt "$tmp/f2"; sleep 8
echo "node-c f2.txt $(sum c f2.txt)"
step "$C start node-a"; $C start node-a; wait_healthy 3; sleep 8
for x in a b c; do mem $x; done
echo "node-a f2.txt $(sum a f2.txt)"
step "$C restart node-b (data kept, incarnation advances)"; $C restart node-b; wait_healthy 3; sleep 6; mem b; syncv b

echo; echo "################ CW2-AT7: logs, partial files, clean stop"
step "credential strings in logs"; $C logs --no-color | grep -c -E 'eyJ|Bearer|PRIVATE KEY'
step "$C stop"; $C stop
for n in node-a node-b node-c; do $C logs --no-color $n | grep -E 'shutdown completed|stopped cleanly' | tail -2; done
GO_IMAGE=$(grep -E '^GO_IMAGE=' .env 2>/dev/null | cut -d= -f2); GO_IMAGE=${GO_IMAGE:-golang:1.27.3-bookworm}
for v in data-a data-b data-c; do step "find (volume cw2-secure_$v) -name '.tmp-*'   # no partial files"
  docker run --rm -v cw2-secure_$v:/d:ro "$GO_IMAGE" sh -c 'find /d -name ".tmp-*"; ls /d/files /d/state'; done
step "$C down   (volumes kept; down -v deletes them)"; $C down
echo; echo "################ CW2-AT6: conflict policy at version 5 in both arrival orders (own transcript: evidence/week10/conflict-run.txt)"
bash scripts/week10-conflict-check.sh
echo "Delete secrets/ after the lab. It must never be committed or archived."
