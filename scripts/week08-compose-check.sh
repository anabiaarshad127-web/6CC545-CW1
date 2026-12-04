#!/usr/bin/env bash
# Week 8 deployment check (CW2-AT3). Run from the submission root (the folder
# that contains compose.yaml and source/) with Docker running. Writes
# evidence/week08/compose-run.txt. Synthetic data only; no secrets involved.
set -uo pipefail
cd "$(dirname "$0")/.."
out=evidence/week08/compose-run.txt
mkdir -p evidence/week08
exec > >(tee "$out") 2>&1
step() { printf '\n$ %s\n' "$*"; }
healthy() { [ "$(docker compose ps --format '{{.Health}}' | grep -c '^healthy$')" -eq "$1" ]; }
wait_healthy() { for _ in $(seq 1 60); do healthy "$1" && { echo "ok: $1 healthy"; return 0; }; sleep 2; done; echo "FAILED: not healthy"; docker compose ps; return 1; }

echo "Date: $(date -u +%Y-%m-%dT%H:%M:%SZ)  Commit: $(git rev-parse HEAD)"
step docker version; docker version --format 'client {{.Client.Version}} server {{.Server.Version}} {{.Server.Os}}/{{.Server.Arch}}'
step docker compose version; docker compose version
GO_IMAGE=$(grep -E '^GO_IMAGE=' .env 2>/dev/null | cut -d= -f2); GO_IMAGE=${GO_IMAGE:-golang:1.27.3-bookworm}
RUNTIME_IMAGE=$(grep -E '^RUNTIME_IMAGE=' .env 2>/dev/null | cut -d= -f2); RUNTIME_IMAGE=${RUNTIME_IMAGE:-debian:bookworm-slim}
docker pull -q "$GO_IMAGE" >/dev/null 2>&1; docker pull -q "$RUNTIME_IMAGE" >/dev/null 2>&1
step "build images (digest if pulled from a registry, otherwise the local image ID)"
for i in "$GO_IMAGE" "$RUNTIME_IMAGE"; do echo "$i $(docker image inspect --format '{{if .RepoDigests}}{{index .RepoDigests 0}}{{else}}{{.Id}} (local){{end}}' "$i")"; done
docker run --rm "$GO_IMAGE" go env GOVERSION

step "1. plumbing check with the supplied probe (APP_PACKAGE=./cmd/deploycheck) - setup evidence only"
APP_PACKAGE=./cmd/deploycheck docker compose up --build -d >/dev/null 2>&1
wait_healthy 3
curl -s http://127.0.0.1:8081/healthz; echo
APP_PACKAGE=./cmd/deploycheck docker compose down >/dev/null 2>&1

step "2. ordinary tests in the image (race detector, cgo build stage)"
docker build --target test -q --build-arg GO_IMAGE="$GO_IMAGE" . && echo "test target passed (go test -race ./... inside $GO_IMAGE)"

step "3. real node: APP_PACKAGE=./cmd/node"
export APP_PACKAGE=./cmd/node
step docker compose config --quiet; docker compose config --quiet && echo "compose file valid"
docker compose config | grep -E 'APP_PACKAGE|NODE_ID|PEER_SEEDS|127.0.0.1:808'
step "docker compose down -v   # empty volumes, as on a fresh checkout"; docker compose down -v >/dev/null 2>&1; echo "cw2-lab volumes left: $(docker volume ls -q | grep -c '^cw2-lab_')"
step docker compose up --build -d; docker compose up --build -d
wait_healthy 3
step docker compose ps; docker compose ps --format 'table {{.Service}}\t{{.State}}\t{{.Health}}\t{{.Ports}}'
for p in 8081 8082 8083; do step "curl -s http://127.0.0.1:$p/healthz"; curl -s http://127.0.0.1:$p/healthz; echo; done
sleep 3
step "curl -s http://127.0.0.1:8081/v1/peers   # registered from PEER_SEEDS (node-b:9090)"; curl -s http://127.0.0.1:8081/v1/peers; echo
step "curl -s http://127.0.0.1:8081/v1/diagnostics   # one snapshot: peers and availability, files, events"; curl -s http://127.0.0.1:8081/v1/diagnostics; echo
step "curl -s 'http://127.0.0.1:8081/v1/remote-files?peer_id=node-b'   # node-a -> node-b over gRPC by service name"
curl -s 'http://127.0.0.1:8081/v1/remote-files?peer_id=node-b'; echo

printf 'synthetic week 8 file\n' > /tmp/w8.txt
H=$( (sha256sum /tmp/w8.txt 2>/dev/null || shasum -a 256 /tmp/w8.txt) | cut -c1-64)
step "upload to node-a (sha256 $H)"
curl -s -X PUT -H "X-Content-SHA256: $H" --data-binary @/tmp/w8.txt http://127.0.0.1:8081/v1/files/w8.txt; echo
step "curl -s http://127.0.0.1:8082/v1/files   # node-b: separate volume, no sync yet -> []"; curl -s http://127.0.0.1:8082/v1/files; echo
step "docker volume ls"; docker volume ls --format '{{.Name}}' | grep cw2-lab
step "one container per node: network alias (service name) and its own volume"
for n in node-a node-b node-c; do docker inspect "$(docker compose ps -q $n)" --format "{{.Name}}  aliases={{range \$k,\$v := .NetworkSettings.Networks}}{{\$k}}:{{join \$v.Aliases \",\"}}{{end}}  volume={{range .Mounts}}{{.Name}}->{{.Destination}}{{end}}"; done

step "4. stop node-b; node-a stays healthy and the remote call fails within the timeout"
docker compose stop node-b
curl -s -o /dev/null -w 'node-a /healthz -> %{http_code}\n' http://127.0.0.1:8081/healthz
curl -s -w '\n(time %{time_total}s)\n' 'http://127.0.0.1:8081/v1/remote-files?peer_id=node-b'
step docker compose start node-b; docker compose start node-b; wait_healthy 3
curl -s 'http://127.0.0.1:8081/v1/remote-files?peer_id=node-b'; echo

step "5. stop and start every container: the file and its SHA-256 survive on node-a's volume"
docker compose stop; docker compose ps -a --format 'table {{.Service}}\t{{.State}}'
docker compose start; wait_healthy 3
curl -s http://127.0.0.1:8081/v1/files; echo
echo "w8.txt from node-a after restart: $(curl -s http://127.0.0.1:8081/v1/files/w8.txt | (sha256sum 2>/dev/null || shasum -a 256) | cut -c1-64)  (uploaded $H)"
step "restart node-a alone"; docker compose restart node-a; wait_healthy 3
curl -s http://127.0.0.1:8081/v1/files; echo
step "docker compose logs --no-color (plain lines)"; docker compose logs --no-color | grep -vE '"level"' | tail -20
step docker compose down; docker compose down
step "docker compose up -d; data still there after down"; docker compose up -d >/dev/null 2>&1; wait_healthy 3
curl -s http://127.0.0.1:8081/v1/files; echo
docker compose down
echo "(down -v would delete the volumes; it is not part of the normal workflow)"
rm -f /tmp/w8.txt
echo done
