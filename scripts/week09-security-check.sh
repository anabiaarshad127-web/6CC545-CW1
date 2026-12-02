#!/usr/bin/env bash
# Week 9 secure deployment check (CW2-AT4). Run from the submission root (the
# folder with compose.secure.yaml and source/) with Go and Docker available.
# Writes evidence/week09/compose-secure-run.txt. Credentials are created in a
# NEW private directory outside Git; tokens go to 0600 files and are never
# printed. Synthetic data only.
set -uo pipefail
cd "$(dirname "$0")/.."
out=evidence/week09/compose-secure-run.txt
mkdir -p evidence/week09
exec > >(tee "$out") 2>&1
step() { printf '\n$ %s\n' "$*"; }
C="docker compose -f compose.secure.yaml"
healthy() { [ "$($C ps --format '{{.Health}}' | grep -c '^healthy$')" -eq "$1" ]; }
wait_healthy() { for _ in $(seq 1 60); do healthy "$1" && { echo "ok: $1 healthy"; return 0; }; sleep 2; done; echo "FAILED: not healthy"; $C ps; return 1; }

echo "Date: $(date -u +%Y-%m-%dT%H:%M:%SZ)  Commit: $(git rev-parse HEAD)"
step docker compose version; docker compose version
step go version; (cd source && go version)

if [ -e secrets ]; then
  echo "secrets/ exists; devcert never overwrites. Move it away to rotate, then rerun." ; exit 1
fi
# devcert sets the file modes itself: key files must stay readable inside
# the per-service read-only secret mounts (the containers run as a non-root
# user), so no restrictive umask here. The private parent folder protects them.
step "(cd source && go run ./cmd/devcert -out ../secrets)"; (cd source && go run ./cmd/devcert -out ../secrets)
chmod 700 secrets
umask 077
step "ls -ld secrets; ls -l secrets"; ls -ld secrets; ls -l secrets
step "openssl x509 -in secrets/node-a/server.crt -noout -subject -dates -ext subjectAltName,extendedKeyUsage"
openssl x509 -in secrets/node-a/server.crt -noout -subject -dates -ext subjectAltName,extendedKeyUsage
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
(cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role reader -sub student -ttl 10m) > "$tmp/r"
(cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role writer -sub student -ttl 10m) > "$tmp/w"
printf 'Authorization: Bearer %s\n' "$(cat "$tmp/r")" > "$tmp/hr"; printf 'Authorization: Bearer %s\n' "$(cat "$tmp/w")" > "$tmp/hw"
echo "(reader and writer tokens issued with cmd/devtoken into a private temp folder; not printed)"

step "docker compose down   # the cleartext stack must not run beside the secure one"; docker compose down >/dev/null 2>&1
step "$C config --quiet"; $C config --quiet && echo "compose.secure.yaml valid"
$C config | grep -E 'SECURITY_MODE|PEER_SEEDS|PEER_ALLOWLIST|127.0.0.1:844' | sort | uniq -c
step "$C up --build -d"; $C up --build -d
wait_healthy 3
step "$C ps"; $C ps --format 'table {{.Service}}\t{{.State}}\t{{.Health}}\t{{.Ports}}'
CA="--cacert secrets/ca.crt"
for p in 8441 8442 8443; do step "curl -s $CA https://localhost:$p/healthz"; curl -s $CA https://localhost:$p/healthz; echo; done
step "curl -s -i http://localhost:8441/healthz   # plaintext refused"; curl -s -i http://localhost:8441/healthz | head -1
step "curl -s https://localhost:8441/healthz   # without the lab CA"; curl -s https://localhost:8441/healthz; echo "curl exit $?"
step "curl -s -i $CA https://localhost:8441/v1/files   # no token"; curl -s -i $CA https://localhost:8441/v1/files | grep -iE '^HTTP|^www|^\{'
printf 'synthetic week 9 file\n' > "$tmp/f"; H=$( (sha256sum "$tmp/f" 2>/dev/null || shasum -a 256 "$tmp/f") | cut -c1-64)
step "PUT with the reader token -> 403"; curl -s -i $CA -H @"$tmp/hr" -X PUT -H "X-Content-SHA256: $H" --data-binary @"$tmp/f" https://localhost:8441/v1/files/w9.txt | grep -iE '^HTTP|^\{'
step "PUT with the writer token -> 201"; curl -s -w '\nHTTP %{http_code}\n' $CA -H @"$tmp/hw" -X PUT -H "X-Content-SHA256: $H" --data-binary @"$tmp/f" https://localhost:8441/v1/files/w9.txt
sleep 3
for p in 8441 8442 8443; do step "curl -s $CA -H @reader https://localhost:$p/v1/peers"; curl -s $CA -H @"$tmp/hr" https://localhost:$p/v1/peers; echo; done
step "node-c -> node-a over gRPC with mutual TLS"; curl -s $CA -H @"$tmp/hr" 'https://localhost:8443/v1/remote-files?peer_id=node-a'; echo
step "node-b received node-a's event over the peer listener"; curl -s $CA -H @"$tmp/hr" 'https://localhost:8442/v1/events?kind=peer.file.added'; echo
step "inside node-a: probe the peer listener of node-b WITHOUT a client certificate (must fail)"
$C exec -T node-a /app/probe -url https://node-b:9444/v1/peer/hello -ca /run/secrets/ca.crt; echo "probe exit $? (non-zero = handshake refused)"
step "peer ports are not published to the host"; curl -s $CA https://localhost:9444/ ; echo "curl exit $?"
step "logs contain no credentials: grep -c -E 'eyJ|Bearer|PRIVATE KEY'"; $C logs --no-color | grep -c -E 'eyJ|Bearer|PRIVATE KEY'
step "$C stop   # SIGTERM"; $C stop
$C logs --no-color | grep -E 'stopped cleanly' | tail -3
step "$C down"; $C down
echo "Keep secrets/ private (0700) and outside Git and archives. Delete it after the lab."
