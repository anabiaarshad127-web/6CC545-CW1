#!/usr/bin/env bash
# Week 10 conflict check on the secure Docker Compose deployment (CW2-AT6).
# Run from the submission root with Go and Docker available. Writes
# evidence/week10/conflict-run.txt.
#
# Policy under test: the higher logical version wins; with equal versions the
# larger writer ID wins (node-c > node-b); the same writer and version with
# different content is an equivocation (see the Go tests at the end).
#
# Two runs, each on NEW volumes under the separate Compose project
# "cw2-conflict" (the cw2-secure volumes are not touched):
#   1. node-b and node-c each write same.txt five times while isolated, so
#      both hold version 5 with different content;
#   2. node-a starts empty and the copies arrive in the order b then c
#      (run A) or c then b (run B). node-c's copy must win on all three.
# Credentials: uses secrets/ if present, otherwise creates it with devcert.
# Tokens stay in a private temp folder and are never printed.
set -uo pipefail
cd "$(dirname "$0")/.."
out=evidence/week10/conflict-run.txt
mkdir -p evidence/week10
exec > >(tee "$out") 2>&1
step() { printf '\n$ %s\n' "$*"; }
C="docker compose -p cw2-conflict -f compose.secure.yaml"
echo "Date: $(date -u +%Y-%m-%dT%H:%M:%SZ)  Commit: $(git rev-parse HEAD)"
test -z "$(git status --porcelain -- . ':(exclude)evidence')" && echo "working tree clean outside evidence/ (the transcripts being written)" || { echo "WARNING: uncommitted changes outside evidence/:"; git status --porcelain -- . ':(exclude)evidence'; }
step "go env GOVERSION"; (cd source && go env GOVERSION)
step "docker compose version"; docker compose version
if [ ! -e secrets ]; then
  step "(cd source && go run ./cmd/devcert -out ../secrets)"; (cd source && go run ./cmd/devcert -out ../secrets); chmod 700 secrets
fi
umask 077
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
for r in reader writer; do (cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role $r -sub student -ttl 15m) > "$tmp/$r"; printf 'Authorization: Bearer %s\n' "$(cat "$tmp/$r")" > "$tmp/h$r"; done
echo "(reader and writer tokens issued into a private temp folder; not printed)"
CA="--cacert secrets/ca.crt"; R="-H @$tmp/hreader"; W="-H @$tmp/hwriter"
port() { case $1 in a) echo 8441;; b) echo 8442;; c) echo 8443;; esac; }
sha() { (sha256sum "$1" 2>/dev/null || shasum -a 256 "$1") | cut -c1-64; }
put() { curl -s -o /dev/null -w "PUT $2 on node-$1 -> %{http_code}\n" $CA $W -X PUT -H "X-Content-SHA256: $(sha "$3")" --data-binary @"$3" https://localhost:$(port $1)/v1/files/$2; }
rec() { curl -s $CA $R https://localhost:$(port $1)/v1/sync | python3 -c '
import json,sys
v=json.load(sys.stdin)
f=[x for x in v["files"] if x["name"]=="same.txt"]
f=f[0] if f else None
print("node-'$1'", "same.txt", ("version %d writer %s sha256 %s" % (f["version"], f["writer_id"], f["sha256"][:16])) if f else "absent", "| clock", v["clock"], "| quarantine", len(v["quarantine"]))'; }
body() { printf 'node-%s content: ' "$1"; curl -s $CA $R https://localhost:$(port $1)/v1/files/same.txt; }
healthy_n() { $C ps --format '{{.Service}} {{.Health}}' | grep -c ' healthy$'; }
wait_healthy() { for _ in $(seq 1 60); do [ "$(healthy_n)" -eq "$1" ] && { echo "ok: $1 healthy"; return 0; }; sleep 2; done; echo "FAILED: not healthy"; $C ps; return 1; }
wait_all_c() { for _ in $(seq 1 30); do
  ok=0; for x in a b c; do [ "$(curl -s $CA $R https://localhost:$(port $x)/v1/files/same.txt | sha256sum | cut -c1-64)" = "$SC" ] && ok=$((ok+1)); done
  [ $ok -eq 3 ] && { echo "all three nodes hold node-c's copy"; return 0; }; sleep 2; done; echo "NOT CONVERGED"; return 1; }

printf 'content written by node-b at version 5\n' > "$tmp/b5"; SB=$(sha "$tmp/b5")
printf 'content written by node-c at version 5\n' > "$tmp/c5"; SC=$(sha "$tmp/c5")
echo; echo "node-b's final content sha256 $SB"
echo "node-c's final content sha256 $SC"
echo "expected winner on every node: version 5, writer node-c (equal versions, node-c > node-b)"

docker compose down >/dev/null 2>&1; docker compose -f compose.secure.yaml down >/dev/null 2>&1
step "$C build"; $C build -q && echo built

isolated_writes() {  # $1 = b or c, $2 = final content file
  step "$C up -d node-$1   # alone: its seed is not running"; $C up -d node-$1 2>&1 | tail -1; wait_healthy 1
  for i in 1 2 3 4; do printf 'node-%s draft %d\n' "$1" "$i" > "$tmp/d"; put $1 same.txt "$tmp/d"; done
  put $1 same.txt "$2"; rec $1
  step "$C stop node-$1"; $C stop node-$1 2>&1 | tail -1
}

for run in "A b c" "B c b"; do
  set -- $run; name=$1; first=$2; second=$3
  echo; echo "################ Run $name: arrival order node-$first then node-$second"
  step "$C down -v   # new, empty volumes for this run"; $C down -v >/dev/null 2>&1; echo ok
  isolated_writes b "$tmp/b5"
  isolated_writes c "$tmp/c5"
  step "$C up -d node-a   # starts empty"; $C up -d node-a 2>&1 | tail -1; wait_healthy 1
  rec a
  step "$C start node-$first"; $C start node-$first 2>&1 | tail -1; wait_healthy 2; sleep 12
  rec a; body a
  step "$C start node-$second"; $C start node-$second 2>&1 | tail -1; wait_healthy 3
  wait_all_c
  for x in a b c; do rec $x; done
  for x in a b c; do body $x; done
  step "two more anti-entropy rounds: the decision is stable"; sleep 12; for x in a b c; do rec $x; done
  step "decisions in the logs"; $C logs --no-color | grep -E '"file synchronised"' | python3 -c '
import json,sys
for l in sys.stdin:
    j=json.loads(l.split("|",1)[1])
    print(j["node"], "<-", j["peer"], j["name"], "version", j["version"], "writer", j["writer"], j["sha256"][:16])'
  step "$C stop"; $C stop 2>&1 | tail -1
done
step "$C down -v"; $C down -v >/dev/null 2>&1; echo ok

echo; echo "################ Equivocation: same writer, same version, different content"
echo "(an honest node never produces this, so it is driven through the node's own version book and planner)"
cd source
step "go test ./internal/app ./internal/syncstate -run 'EqualVersionFive|SameWriterSameVersion' -count=1 -v"
go test ./internal/app ./internal/syncstate -run 'EqualVersionFive|SameWriterSameVersion' -count=1 -v 2>&1 | grep -E '^\s*(--- |ok|FAIL|PASS)|tiebreak_test.go|order_test.go'
echo done
