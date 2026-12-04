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
step "go env GOVERSION"; (cd source && go env GOVERSION)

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
step "$C down -v   # empty volumes, as on a fresh checkout"; $C down -v >/dev/null 2>&1; echo "cw2-secure volumes left: $(docker volume ls -q | grep -c '^cw2-secure_')"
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

echo; echo "################ Invalid credentials are rejected (client API, node-a)"
head -c 48 /dev/urandom > "$tmp/forged.key"
(cd source && go run ./cmd/devtoken -key "$tmp/forged.key" -role writer -sub student -ttl 10m) > "$tmp/forged"
(cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role reader -sub student -ttl 1s) > "$tmp/expired"
(cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role reader -sub student -ttl 10m -aud other-api) > "$tmp/aud"
(cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role reader -sub student -ttl 10m -iss someone-else) > "$tmp/iss"
sleep 2
code() { curl -s -o /dev/null -w '%{http_code}' $CA -H "Authorization: Bearer $1" https://localhost:8441/v1/files; }
echo "valid reader token                      -> $(code "$(cat "$tmp/r")")"
echo "token signed with a different key       -> $(code "$(cat "$tmp/forged")")"
echo "expired token (1 s lifetime, 2 s later) -> $(code "$(cat "$tmp/expired")")"
echo "token for another audience              -> $(code "$(cat "$tmp/aud")")"
echo "token from another issuer               -> $(code "$(cat "$tmp/iss")")"
echo "malformed token                         -> $(code not-a-jwt)"
echo "Basic instead of Bearer                 -> $(curl -s -o /dev/null -w '%{http_code}' $CA -H 'Authorization: Basic c3R1ZGVudDpwYXNz' https://localhost:8441/v1/files)"
echo "same valid reader token sent again     -> $(code "$(cat "$tmp/r")")   (limitation: a bearer token can be replayed until it expires; no token ID store)"

echo; echo "################ Certificate validation (client API)"
(cd source && go run ./cmd/devcert -out "$tmp/rogue") >/dev/null 2>&1 && echo "(a second, untrusted lab CA created in the temp folder)"
step "curl --cacert <rogue CA> https://localhost:8441/healthz   # server certificate not trusted"; curl -s --cacert "$tmp/rogue/ca.crt" https://localhost:8441/healthz; echo "curl exit $? (non-zero = refused; the rogue CA has the same name but another key, so the signature check fails)"
step "curl $CA https://wrong-name.test:8441/healthz (resolved to 127.0.0.1)   # name not in the certificate"; curl -s $CA --resolve wrong-name.test:8441:127.0.0.1 https://wrong-name.test:8441/healthz; echo "curl exit $? (60 = name does not match the certificate)"
step "curl $CA --tls-max 1.2 https://localhost:8441/healthz   # TLS 1.2 refused"; curl -s $CA --tls-max 1.2 https://localhost:8441/healthz; echo "curl exit $? (non-zero = TLS 1.2 refused, protocol version alert)"

echo; echo "################ Peer listener (mutual TLS + identity), reached on the Docker bridge address of node-b"
ipb=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$($C ps -q node-b)"); echo "node-b bridge address: $ipb (the peer port is not published to the host)"
P="--resolve node-b:9444:$ipb https://node-b:9444/v1/peer/catalog"
(cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role reader -sub node-a -ttl 10m) > "$tmp/pa"
(cd source && go run ./cmd/devtoken -key ../secrets/jwt.key -role reader -sub node-c -ttl 10m) > "$tmp/pc"
step "node-a certificate + node-a token (authorised node)"; curl -s -o /dev/null -w 'HTTP %{http_code}\n' $CA --cert secrets/node-a/server.crt --key secrets/node-a/server.key -H "Authorization: Bearer $(cat "$tmp/pa")" $P
step "no client certificate"; curl -s -o /dev/null -w 'HTTP %{http_code}\n' $CA -H "Authorization: Bearer $(cat "$tmp/pa")" $P; echo "curl exit $?"
step "client certificate from the rogue CA"; curl -s -o /dev/null -w 'HTTP %{http_code}\n' $CA --cert "$tmp/rogue/node-a/server.crt" --key "$tmp/rogue/node-a/server.key" -H "Authorization: Bearer $(cat "$tmp/pa")" $P; echo "curl exit $?"
step "node-a certificate + a token for node-c (identity mismatch)"; curl -s -w '\nHTTP %{http_code}\n' $CA --cert secrets/node-a/server.crt --key secrets/node-a/server.key -H "Authorization: Bearer $(cat "$tmp/pc")" $P
step "node-a certificate + forged token"; curl -s -w '\nHTTP %{http_code}\n' $CA --cert secrets/node-a/server.crt --key secrets/node-a/server.key -H "Authorization: Bearer $(cat "$tmp/forged")" $P

echo; echo "################ The node refuses to start when a required security setting is missing"
# Same image and Compose definition as node-a, one setting changed each time; --no-deps, so nothing else starts.
refuse() { step "$C run --rm --no-deps $1 node-a"; out=$($C run --rm --no-deps $1 node-a 2>&1); code=$?; echo "$out" | grep -E 'configuration:|node stopped' | tail -2; echo "exit code $code (non-zero = refused to start)"; }
refuse "-e JWT_KEY_FILE="
refuse "-e TLS_CERT_FILE="
refuse "-e CA_FILE=/run/secrets/missing-ca.crt"
refuse "-e PEER_ALLOWLIST="
refuse "-e SECURITY_MODE="

step "logs contain no credentials: grep -c -E 'eyJ|Bearer|PRIVATE KEY'"; $C logs --no-color | grep -c -E 'eyJ|Bearer|PRIVATE KEY'
step "$C stop   # SIGTERM"; $C stop
$C logs --no-color | grep -E 'stopped cleanly' | tail -3
step "$C down"; $C down
echo "Keep secrets/ private (0700) and outside Git and archives. Delete it after the lab."
