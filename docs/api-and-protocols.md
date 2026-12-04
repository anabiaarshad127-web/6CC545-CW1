# API and Protocol Documentation

## Week 2 — JSON REST Status Resource

### Purpose

The node provides a simulated status resource at `/v1/status`. It supports `GET` requests to read the current status and `POST` requests to update it. The accepted status values are `healthy` and `degraded`.

The `/healthz` endpoint has a different purpose. It reports the node's identity and an `ok` value to indicate that the health handler is responding. The simulated status does not automatically stop the server or confirm that other nodes are available.

### Request and response contract

| Request | HTTP status | Meaning |
|---|---:|---|
| `GET /healthz` | 200 | Returns the node identity and health response |
| `GET /v1/status` | 200 | Returns the current simulated status |
| `POST /v1/status` with valid JSON | 200 | Updates and returns the status |
| Unsupported method | 405 | Method not allowed |
| Missing or unsupported content type | 415 | The request must use JSON |
| Malformed JSON or unknown field | 400 | The request is invalid |
| Invalid status or additional JSON value | 400 | The request does not satisfy the API rules |
| Request body exceeding 4096 bytes | 413 | The request body is too large |

The precise response body depends on the request and the error encountered. Clients should use the HTTP status code and JSON error identifier to understand a failed request.

### GET example

Request:

```http
GET /v1/status HTTP/1.1
```

Illustrative response:

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
```

```json
{"status":"healthy"}
```

The example shows one possible response. The actual value may be `healthy` or `degraded`, depending on the most recent successful update.

### POST example

Request:

```http
POST /v1/status HTTP/1.1
Content-Type: application/json
```

```json
{"status":"degraded"}
```

Illustrative response:

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
```

```json
{"status":"degraded"}
```

The handler decodes and validates the submitted status before updating the stored value. If validation fails, the request should be rejected without changing the previous status.

These request and response examples explain the API contract. They are not presented as actual command output.

### JSON body validation

The REST handler applies validation to incoming requests. The documented rules are:

- The request must contain one JSON object.
- The `status` field must contain `healthy` or `degraded`.
- Unknown fields are rejected.
- Malformed JSON, arrays, `null` and additional JSON values are rejected.
- The maximum request body size is 4096 bytes.
- A valid body of up to the permitted size can be accepted.
- `application/json; charset=utf-8` is accepted.
- A missing or unsupported content type is rejected with HTTP 415.

The JSON decoder rejects unknown fields, but Go's standard JSON decoder does not automatically reject repeated occurrences of a known field. This is a limitation to consider when extending the validation rules.

### Error response format

Errors are returned as JSON objects containing an `error` field.

For example, an invalid JSON request may produce:

```http
HTTP/1.1 400 Bad Request
Content-Type: application/json; charset=utf-8
```

```json
{"error":"invalid_json"}
```

This is an illustrative example. The actual error identifier depends on the failure. For instance, the recorded invalid-status request returned `{"error":"invalid_status"}`.

The HTTP status communicates the general outcome, while the error identifier provides more specific information about the rejected request.

### State invariant

A rejected request must not change the status stored before that request. The handler should complete decoding and validation before updating the state.

This rule prevents an invalid request from partially updating the resource. Tests should check both the error response and the stored status after a rejected request.

### Design rationale and limitations

Separating the status resource from the health endpoint gives each endpoint a clear responsibility. `GET` reads the current representation, while `POST` updates it. This design is easier to understand and test than using one endpoint for unrelated operations.

HTTP 200 is appropriate for a successful update because the response returns the updated representation of an existing resource. HTTP 201 is generally used when an operation creates a new resource.

The body-size limit restricts the amount of request data processed. Server timeouts address a different concern by limiting how long certain network operations can take.

The status is simulated rather than a complete health-monitoring mechanism. A value of `degraded` does not automatically stop the node, and a value of `healthy` does not prove that another node is reachable. The service is intended for local coursework demonstrations and does not provide authentication.

### Verification

The Week 2 evidence records that all 13 `TestWeek02_REST` cases passed. The tests cover GET and POST requests, JSON content types, malformed JSON, unknown fields, invalid status values, multiple JSON values, `null`, arrays, oversized bodies and unsupported methods.

The recorded manual checks showed an initial GET returning HTTP 200 with `{"status":"healthy"}`. A valid POST changed the status to `degraded`. A POST with `{"status":"banana"}` returned HTTP 400 with `{"error":"invalid_status"}`. A subsequent GET confirmed that the rejected update had not changed the stored status.

The evidence also records a successful full Go test run and `go vet ./...`. These results support the behaviour tested in the recorded run; they do not demonstrate authentication or secure communication between remote nodes.

---

## Week 4 — TCP and UDP Inter-Node Messaging

### Purpose

Each node provides TCP and UDP listeners for exchanging validated messages with another node. Accepted messages are stored in a bounded in-memory inbox and can be retrieved through `GET /v1/messages`.

The implementation demonstrates two transport protocols in a local coursework environment. The supplied run scripts use loopback addresses, and the implementation does not provide authentication.

### Message format

Messages are encoded as JSON and contain the following fields.

| Field | Meaning |
|---|---|
| `version` | Protocol version; the implementation uses version 1 |
| `request_id` | Identifier for an individual request |
| `node_id` | Identifier supplied by the sending node |
| `text` | Message text |

The receiver validates incoming messages before accepting them. The documented validation rules include the protocol version, identifiers, non-empty text, valid UTF-8, JSON structure and message-size limit.

The encoded message limit is documented as 4096 bytes. The submitted implementation should be checked to confirm that this limit is applied consistently to both transports.

A `node_id` identifies the sender in the application protocol, but it does not prove the sender's identity because authentication is not implemented.

### TCP framing

TCP provides an ordered byte stream rather than separate application-message boundaries. Therefore, each message is sent with a four-byte unsigned, big-endian length prefix followed by the JSON payload.

The receiver reads the header and then the declared payload. It must not assume that one network read will return a complete message, because TCP data may arrive in smaller pieces.

The receiver validates the declared length before processing the payload. Zero-length or oversized frames are rejected according to the protocol rules. Handling partial reads and incomplete frames is important because it prevents fragments of a message from being treated as complete input.

### UDP transport

UDP sends each encoded JSON message as an individual datagram. Unlike TCP, it preserves datagram boundaries and does not require the same length-prefix framing.

The receiver validates incoming datagrams and sends an acknowledgement when a valid message is accepted. However, UDP does not guarantee delivery, ordering or retransmission. Datagrams may be lost or duplicated.

A sender may encounter a timeout or network error if a response does not arrive. Such an outcome does not, by itself, prove whether the receiver processed the original datagram. Automatic retries should not be claimed unless they are supported by the implementation.

### Acknowledgement

A successful acknowledgement uses the following fields.

| Field | Meaning |
|---|---|
| `version` | Protocol version |
| `request_id` | Identifier of the request being acknowledged |
| `receiver` | Identifier of the receiving node |
| `accepted` | Indicates whether the message was accepted |

For TCP, the sender checks the acknowledgement version, request identifier, acceptance flag and receiver field, as described by the protocol implementation.

An acknowledgement indicates that the receiver accepted the message and returned a response. It does not guarantee permanent storage. Messages are held in memory and may be lost when the node process stops.

### HTTP inbox endpoint

`GET /v1/messages` returns the messages currently held in the node's inbox as a JSON array. The documented inbox retains a bounded recent history of up to 20 messages.

Request:

```http
GET /v1/messages HTTP/1.1
```

Illustrative response:

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
```

```json
[
  {
    "version": 1,
    "request_id": "tcp-1",
    "node_id": "node-a",
    "text": "hello"
  }
]
```

The response illustrates the message structure and is not a recorded test transcript. Only GET is intended for this endpoint; unsupported methods should receive HTTP 405.

### Demonstration ports

The supplied run scripts use the following loopback addresses.

| Node | HTTP | TCP | UDP | gRPC |
|---|---|---|---|---|
| Node A | `127.0.0.1:8081` | `127.0.0.1:8181` | `127.0.0.1:8281` | `127.0.0.1:9091` |
| Node B | `127.0.0.1:8082` | `127.0.0.1:8182` | `127.0.0.1:8282` | `127.0.0.1:9092` |

These ports are for the local demonstration configuration. They do not imply that the nodes are publicly accessible.

### TCP and UDP comparison

TCP provides reliable, ordered byte-stream delivery while the connection remains usable. The application adds explicit framing so that the receiver can identify individual messages. TCP is useful when ordered delivery matters, although connection handling and stream processing introduce additional complexity.

UDP preserves datagram boundaries and has lower transport overhead, but delivery is not guaranteed and packets may be lost, duplicated or reordered. Acknowledgements and request identifiers help the application observe communication outcomes, but they do not make UDP inherently reliable or provide authentication.

Using both transports demonstrates how the same application-level messaging task can be implemented over different transport protocols. Using TCP alone would simplify the design but would not demonstrate the differences between stream-based and datagram-based communication.

### Design rationale and limitations

The bounded in-memory inbox provides a simple way to inspect accepted messages through an HTTP endpoint. It avoids the additional complexity of persistent storage, but messages are not retained after the process stops.

The protocol validates incoming data before accepting messages. TCP framing handles the fact that a stream does not preserve application-message boundaries, while UDP processes individual datagrams. These approaches address different transport requirements.

The prototype is designed for local coursework testing. Node IDs and request IDs support identification and correlation within the protocol but do not authenticate the sender. The implementation should not be described as secure communication over an untrusted network.

### Verification evidence

The Week 4 evidence records that the targeted IPC tests passed. The recorded test coverage includes TCP and UDP round trips, TCP frame fragmentation and size limits, invalid messages, cancelled clients, oversized TCP frames, oversized UDP datagrams and incomplete TCP frame timeouts.

The evidence also records successful completion of the full Go test suite, the race-enabled test suite and `go vet ./...`.

Manual client commands were recorded for sending TCP and UDP messages in both directions between Node A and Node B. The commands targeted Node A's TCP and UDP ports `8181` and `8281`, and Node B's ports `8182` and `8282`. The evidence also records queries to both nodes' `/v1/messages` endpoints.

These statements summarise the recorded evidence. They do not claim that a stopped-node failure scenario was manually reproduced, because that scenario is not established by the cited Week 4 command record. The test results apply to the cases actually executed, not every possible network condition.

---

## Week 5 — gRPC Remote File Metadata

### Purpose

The node provides a gRPC service that allows a client to request file metadata from a remote node. Protocol Buffers define the request and response structures, while gRPC provides the remote procedure call between the client and server.

The service returns metadata rather than transferring file contents.

### Service contract

The service is defined in `api/files/v1/files.proto`.

| Item | Definition |
|---|---|
| Service | `FileService` |
| RPC method | `ListFiles` |
| Request | `ListFilesRequest` |
| Response | `ListFilesResponse` |
| Request field | `requester_id` — string |
| Response fields | `files` — repeated `FileMetadata`; `node_id` — string |

Each `FileMetadata` record contains the following fields.

| Field | Type | Meaning |
|---|---|---|
| `name` | string | File name |
| `size` | int64 | File size |
| `sha256` | string | SHA-256 digest |
| `modified_unix` | int64 | Modification time represented as a Unix timestamp |

The Protocol Buffers definition establishes the structure of the RPC request and response. The generated Go code is used by the client and server to exchange these messages.

### Request and response flow

The client calls `ListFiles` with a `ListFilesRequest` containing the requester's ID. The server responds with the serving node's identity and a list of file metadata.

The HTTP endpoint `GET /v1/remote-files?peer_id=node-b` provides a REST interface to this operation. The local node uses its peer registry to identify the remote peer and requests metadata through gRPC. The HTTP handler then returns the result to the HTTP client as JSON.

The HTTP response is the application's REST representation of the result. It should not be confused with the original Protocol Buffers message transmitted over gRPC.

### Error handling and limitations

A remote call can fail if the server is unavailable, the request is cancelled or its deadline expires. The client and HTTP handler must handle these outcomes instead of assuming that every request will succeed.

An empty file list can be a valid response. It should not automatically be treated as an error merely because no metadata is returned.

The `requester_id` field is an unverified claim and does not establish the requester's identity. Similarly, the returned `node_id` is not proof of the server's identity. Authentication requires additional mechanisms that are outside this prototype's demonstrated capabilities.

The HTTP remote-file endpoint translates remote-call outcomes into HTTP responses: HTTP 400 for an invalid remote request, HTTP 502 for other remote-call failures, HTTP 503 when the remote service is unavailable, and HTTP 504 when the remote call times out or is cancelled. A missing peer returns HTTP 404.

The prototype uses local coursework configuration and does not provide TLS or authentication. It should not be presented as secure communication for an untrusted network.

### Design rationale and limitations

Protocol Buffers provide a defined service contract, and gRPC supports remote invocation of the metadata operation. The HTTP adapter allows clients to request remote metadata through the node's REST interface.

An alternative would be to obtain metadata through a remote HTTP endpoint. The gRPC approach demonstrates the use of a separate remote procedure call interface alongside REST and TCP/UDP messaging.

The service returns metadata only; it does not transfer file contents. Peer registration is manual, and the local registry determines which peers can be addressed through the HTTP adapter. This limits automatic discovery but keeps the prototype's behaviour straightforward to demonstrate and test.

### Verification

The Week 5 evidence records successful completion of the following checks:

- `go build ./...`
- `go test ./... -count=1 -timeout 30s`
- `go test -race ./... -count=1 -timeout 60s`
- `go vet ./...`
- `git diff --check`

The recorded manual checks showed both nodes' `/healthz` endpoints returning HTTP 200. Node B's `/v1/files` endpoint returned HTTP 200 and listed `diagram.txt` and `notes.txt`.

Registering Node B in Node A returned HTTP 201. The recorded request to `/v1/remote-files?peer_id=node-b` returned HTTP 200, with `node_id` set to `node-b` and metadata for both files, including sizes, SHA-256 hashes and modification timestamps.

These results support the successful remote metadata-listing path. They do not, by themselves, prove that timeout, cancellation, empty-result and every request-validation scenario was manually demonstrated. Such cases should be described as automated-test coverage only where the actual tests confirm that coverage.

---

## Week 4 update — CW1 feedback fixes

Two problems from the CW1 feedback were fixed at the start of CW2, because peers talk to each other concurrently in CW2.

### Concurrent TCP server

In CW1, `ServeTCP` handled each connection inside the accept loop, so one idle client blocked every other message for up to the timeout. Each accepted connection now runs in its own goroutine. At most 32 connections (`MaxTCPConns`) are served at once. When all 32 slots are busy, the accept loop waits for a free slot, so extra clients wait in the kernel backlog instead of being refused. A connection must send its first byte within a quarter of the timeout (500 ms with the default 2 s) and finish within the full timeout. This releases the slots held by idle clients quickly.

### Text length rule

Message text must now be 1 to 512 bytes of valid UTF-8 (`MaxText`). The 4,096-byte limit still applies to the whole encoded frame. A 600-character message, which CW1 accepted, is now rejected.

### Verification

`TestCW1Fix_64IdleConnectionsThenValidMessage` repeats the marker's live check. It opens 64 idle connections and then sends one valid message with a 5 s client timeout. The message was acknowledged after about 0.94 s, and the server closed all 64 idle connections. Other tests check that one idle client does not delay another, that no more than 32 handlers run at once, that shutdown with idle connections returns immediately, and the text length boundaries (512 bytes accepted, 513 rejected).

---

## Week 6 — Indirect Communication (Publish/Subscribe Events)

### Event contract

`internal/events` follows the supplied wireframe. An event has four string fields and nothing else:

| Field | Meaning |
|---|---|
| `ID` | Unique within the origin node's history: `<node>-<start time in base 36>-<counter>`, so IDs do not repeat after a restart. |
| `Kind` | The topic, 1 to 64 printable characters. |
| `Origin` | The node where the fact happened. |
| `Name` | The affected file. |

Events carry metadata only: no file content, tokens or keys. Each field is limited to 256 bytes. `file.added` is a completed fact: in Week 6 it means "the node's catalogue accepted this metadata record", and from Week 7 it means "the storage commit succeeded". `peer.file.added` means "a peer told us about its own `file.added`".

### Delivery policy

- Each subscriber has its own queue (`-event-buffer`, default 64). Two subscribers each receive every event (fan-out).
- `Publish` never waits. If a subscriber's queue is full, that subscriber misses the new event (drop-newest) and the others still get it. `Publish` returns exact `Delivered` and `Dropped` counts for the call.
- Delivered means accepted into a queue, not processed. The bus is in memory: there is no replay after a crash and no exactly-once guarantee. Missed notifications are repaired later by comparing current state (Week 10 reconciliation).
- After `Close`, `Publish` and `Subscribe` return `ErrClosed`.

### Ownership and shutdown

The bus owns every channel and is the only code that closes one. `Publish`, `Cancel` and `Close` all take the same mutex; `Publish` uses non-blocking sends while holding it, so it never waits for a reader under the lock. A send and a close on the same channel cannot overlap, and a channel is removed from the map before it is closed, so it is closed once. `Cancel` is idempotent (`sync.Once`), and events already queued can still be drained after it. On shutdown the node closes its listeners, then closes the bus; the consumers see their channels close and return; the node then waits for every goroutine.

### Consumers in the node

One bus is created in `Wire` and shared by all publishers. Two consumers subscribe to each kind:

- audit: one JSON log line per event (`id`, `kind`, `origin`, `name`)
- counter: counts per kind and keeps the last 100 events for `GET /v1/events`

### Application operation

`POST /v1/files` registers one metadata record (`application/json`, the CW1 `FileMetadata` shape). The record is validated, added to the catalogue, and only then is `file.added` published. A rejected record gets 400 `invalid_file_metadata` and no event. Week 7 replaces this route with a verified content upload.

### Peer notification (Forward)

`Bus.Forward` runs one worker that subscribes to `file.added` and offers each event to a transport callback. In Week 6 the callback is the CW1 TCP client, and the targets are given with `-notify host:port` (loopback only, closed local lab). The text of the TCP message is `cw2-event <event JSON>`.

| Setting | Value |
|---|---|
| Deadline per attempt | 2 s |
| Attempts per event | 3, with 100 ms then 200 ms backoff |
| After the last failure | the event is dropped and `forward_dropped` is counted |

The receiver checks the event, ignores events from itself, ignores an (origin, ID) pair it has seen among the last 256, and publishes it locally as `peer.file.added`. That kind is never forwarded, so an event cannot loop between nodes. A retry may repeat delivery to a peer that already got it; the dedupe window absorbs that.

### Endpoint

`GET /v1/events?kind=<kind>` returns the recent events and counters: `queue_delivered`, `queue_dropped`, `publish_failed`, `forward_sent`, `forward_retried`, `forward_dropped`, `subscribers` and the counter consumer's per-kind totals. `kind` must be a valid topic or the response is 400 `invalid_kind`.

### Verification

The supplied `contract_test.go` (acceptance tag) and `internal/events/bus_test.go` cover fan-out against work sharing, drop-newest, draining after cancel, publish while subscribers join and leave (50 rounds), and a failing peer that is retried and then dropped. `internal/app/events_test.go` runs two real nodes: an HTTP request reaches both consumers on node A and node B, a rejected request publishes nothing, a duplicate notification is published once, and an unreachable peer does not delay the HTTP response. Evidence: `evidence/week06/`.

---

## Week 7 — Concurrency-Safe File Storage

### Storage contract

`internal/storage` follows the supplied wireframe:

| Function | Contract |
|---|---|
| `New(root, maxBytes)` | Creates the root (mode 0700); a symlinked root is refused. |
| `ValidateName(name)` | 1–128 ASCII letters, digits, `.`, `_`, `-`; first character a letter or digit; no `..`, no trailing dot, no Windows device name (`CON`, `NUL`, `COM1`… with any extension). Invalid names are rejected, never rewritten. |
| `Put(ctx, name, r, size, sha)` | Stores exactly `size` bytes whose SHA-256 is `sha` (64 lowercase hex). Both are expectations checked against the bytes that arrive. |
| `Open(name)` | Returns the content and the metadata of one committed version. The caller closes the reader. A missing name returns an error that wraps `os.ErrNotExist`. |
| `Snapshot()` | A detached, name-sorted copy of committed metadata. |

The node's data directory is `-data`; content lives in `<data>/files`, a folder that only this node process owns.

### Write path and invariants

1. Check the name, the size claim (`0..maxBytes`) and the digest format before creating anything.
2. Stream into a private temporary file `.tmp-<random>` in the same folder, reading at most `size+1` bytes so that one extra byte is detected without an unbounded read. The context is checked between chunks.
3. Compare the exact length and the SHA-256, `fsync` and close the file.
4. Take the write lock, rename over the visible name and update the index, then release the lock. The directory is synced afterwards (best effort).
5. Every failure path deletes the temporary file, and the previous committed version stays as it was.

`Open` takes the read lock while it opens the file and copies its metadata, so the two always describe the same version. On Linux, the lab platform, an open file handle keeps reading the version it opened even after a later rename. Go does not promise atomic rename on every platform, so these semantics were tested on Linux only. Rename gives atomic visibility; it is not proof of crash durability. A local `io.Reader` can block without seeing the context, so the HTTP server's read timeout bounds the upload body.

A mutex in one process cannot protect a folder that another process writes; each node has its own folder, and in Compose its own volume.

### Endpoints

| Method and path | Purpose |
|---|---|
| `PUT /v1/files/{name}` | Upload. `Content-Length` is the expected size and `X-Content-SHA256` the expected digest; both are required. |
| `GET` or `HEAD /v1/files/{name}` | Download with `Content-Length` and `X-Content-SHA256`. |
| `GET /v1/files` | The CW1 catalogue, rebuilt from the store after each commit. gRPC `ListFiles` reads the same catalogue. |

| Status | Body | When |
|---|---|---|
| 201 / 200 | `{"file":…, "event":{"delivered":n,"dropped":m}}` | New file / replacement committed. |
| 400 | `invalid_file_name` or `invalid_sha256_header` | Bad name, or digest header missing or malformed. |
| 411 | `length_required` | No `Content-Length` (chunked upload). |
| 413 | `file_too_large` | Over `-max-file-bytes` (default 10 MiB). |
| 422 | `integrity_failed` | Short body, extra bytes or digest mismatch. |
| 404 | `file_not_found` | Download of a missing name. |

With `-data`, the Week 6 metadata-only `POST /v1/files` returns 405: metadata without content would be a second, inconsistent source of truth.

### Events

`file.added` is now published only after the commit and the catalogue refresh. The upload response reports how many subscriber queues accepted or dropped the event. A dropped notification never removes the committed file.

### Verification

Supplied contract tests (acceptance tag) and `internal/storage/store_test.go`: names on every path, a short body, one extra byte, a corrupted body, a reader error and cancellation part way (each leaves the previous version and no temporary file), a zero-byte file, a reader that keeps its version during replacement, and 8 writers with 8 readers on one name. `internal/app/storage_test.go`: the real HTTP route, REST and gRPC reading the same metadata, rejected uploads publishing nothing, and 20 parallel uploads. Evidence: `evidence/week07/`.

---

## Week 8 — Configuration, Deployment and Readiness

### External configuration

Values come from a command-line flag, then an environment variable, then the documented local default. An explicit flag always wins. Without any of the new variables the node behaves exactly as in CW1 (loopback only).

| Variable | Flag | Meaning |
|---|---|---|
| `NODE_ID` | `-id` | Node identity. |
| `HTTP_ADDR` | `-http` | HTTP listen address (`0.0.0.0:8080` in a container). |
| `GRPC_ADDR` | `-grpc` | gRPC listen address (`0.0.0.0:9090`). |
| `HTTP_ADVERTISE` | `-http-advertise` | URL other nodes use for this node's API, e.g. `http://node-a:8080`. |
| `GRPC_ADVERTISE` | `-grpc-advertise` | `host:port` other nodes use for gRPC, e.g. `node-a:9090`. |
| `DATA_DIR` | `-data` | The node's own data directory (one volume per node). |
| `PEER_SEEDS` | `-peer-seeds` | Comma-separated bootstrap candidates (Week 8: gRPC `host:port`). At most 8. |
| `MAX_FILE_BYTES` | `-max-file-bytes` | Largest accepted file (default 10 MiB, at most 100 MiB). |

### Deployment mode and validation

A node is in deployment mode when its HTTP or gRPC listener is not a loopback address. The CW1 loopback rule was kept for every other case, and deployment mode adds its own checks instead of removing validation:

- `DATA_DIR` is required.
- `HTTP_ADVERTISE` must be `http://host:port` and `GRPC_ADVERTISE` `host:port`, where host is an IP or a lowercase lab DNS name. `0.0.0.0`, paths, queries and user information are refused: an unspecified address is a listen address, never a destination.
- The CW1 TCP and UDP sockets stay loopback-only. They are kept for regression tests in their closed scope and are not part of the deployment.
- Peer addresses in the registry may then be lab host names such as `node-b:9090`. An advertised address is untrusted input: accepting it does not authorise contacting arbitrary hosts.

Invalid configuration stops the node before any listener opens.

### Seeds

For each seed the node calls the gRPC `ListFiles` method with the normal timeout. A seed that answers is registered in the CW1 peer registry under the node ID it reports, with its gRPC address (its HTTP address is unknown, so it is left empty), and `peer.discovered` is published. A seed that is not up yet is retried every second, at most 60 times. Peers can start in any order: there is no startup dependency between them. In Week 8 the reported ID is an unauthenticated claim in the closed lab; Week 9 binds identities to certificates. Docker DNS gives reachability, not membership or authentication.

### Health and readiness

`GET /healthz` reports local readiness only: 503 `not_ready` until storage has been recovered and the HTTP listener is open, then 200 with the node ID, and 503 again once shutdown starts. It does not depend on peers, because a peer failure is expected behaviour. It contains no file list or other sensitive data. The Compose health check calls it with the supplied `cmd/probe`.

### Restart and recovery

`Store.Recover` runs before the node reports ready. It removes leftover `.tmp-` files, skips symlinks, folders, invalid names and oversized files without following them, re-hashes every committed file and only then replaces the index. Validity is never inferred from a name.

### Shutdown

The node stops on SIGINT or SIGTERM (`docker stop`). It marks itself not ready, stops gRPC, closes listeners, cancels workers (seed retries, Forward), closes the event bus, waits for every goroutine, and shuts the HTTP server down within `-timeout`. Library code never calls `os.Exit`.

The Compose layout is in `docs/deployment.md`.

---

## Week 9 — TLS, JWT Roles and Mutual TLS

The secure profile is `SECURITY_MODE=required`. The threat model, assets and the HS256 limitation are in `docs/threat-model.md`.

### Configuration

| Variable | Flag | Meaning |
|---|---|---|
| `SECURITY_MODE` | `-security-mode` | `required` (TLS, JWT, mutual TLS) or `insecure-lab` (the Week 8 cleartext Compose profile). A non-loopback listener needs one of them; otherwise the node refuses to start. |
| `TLS_CERT_FILE`, `TLS_KEY_FILE` | `-tls-cert`, `-tls-key` | Node certificate and key. The certificate's URI SAN must be `spiffe://cw2.local/<NODE_ID>`. |
| `CA_FILE` | `-ca` | Trust bundle for servers and clients. |
| `JWT_KEY_FILE` | `-jwt-key` | Shared HS256 key, at least 32 bytes. |
| `JWT_ISSUER`, `JWT_AUDIENCE` | `-jwt-issuer`, `-jwt-audience` | Expected `iss` and `aud` (defaults `cw2-lab`, `cw2-api`). |
| `PEER_HTTP_ADDR`, `PEER_HTTP_ADVERTISE` | `-peer-http`, `-peer-http-advertise` | Peer HTTPS listener (`0.0.0.0:9444`) and its URL (`https://node-a:9444`). |
| `PEER_ALLOWLIST` | `-peer-allowlist` | Enrolled node IDs. Required with gRPC or the peer listener. A node ignores its own ID. |
| `PEER_SEEDS` | `-peer-seeds` | In secure mode: peer URLs `https://node-b:9444`, not gRPC addresses. |

In secure mode `HTTP_ADVERTISE` must be `https://`, every file must load, the certificate identity must equal `NODE_ID`, and the cleartext `-notify` path is refused. Any failure stops the node before a listener opens.

### Listeners

| Port (Compose) | Transport | Callers | Authorisation |
|---|---|---|---|
| 8443 client API | TLS 1.3, server certificate | users | `/healthz` public; `GET`/`HEAD` need `reader`; other methods need `writer`. |
| 9443 gRPC | TLS 1.3, client certificate required | peers | enrolled identity + reader token with `sub` = identity; `requester_id` must equal identity. |
| 9444 peer HTTPS | TLS 1.3, client certificate required | peers | enrolled identity; all routes except `hello` also need a reader token with `sub` = identity. |

### Client API errors

| Status | Body | When |
|---|---|---|
| 401 + `WWW-Authenticate: Bearer realm="cw2"` | `{"error":"missing_or_malformed_token"}` | no `Authorization`, two of them, another scheme, an empty or spaced token. |
| 401 + `WWW-Authenticate: …error="invalid_token"` | `{"error":"invalid_token"}` | bad signature, algorithm other than HS256, wrong issuer or audience, expired, not yet valid, missing `exp`/`nbf`/`sub`, unknown role, over 8 KiB. |
| 403 | `{"error":"insufficient_role"}` | a valid reader token on a write. |

Plain HTTP to the HTTPS port is answered with `400 Client sent an HTTP request to an HTTPS server`.

### Peer routes (port 9444)

| Route | Purpose |
|---|---|
| `GET /v1/peer/hello` | Returns `{"node_id","grpc_advertise","peer_url"}`. Needs an enrolled certificate but no token: the caller does not yet know whom it reached and never sends a token blindly. The caller accepts the answer only if `node_id` equals the certificate identity. |
| `POST /v1/peer/events` | One `events.Event` (JSON, at most 4 KiB). `origin` must equal the caller's identity (403 `origin_mismatch`). 202 `{"accepted":bool}`; duplicates are accepted but ignored. |
| `GET`/`HEAD /v1/peer/files/{name}` | Verified file transfer for Week 10: content with `Content-Length` and `X-Content-SHA256`. |

Other errors: 401 `client_certificate_required`, 403 `peer_not_enrolled`, 403 `token_subject_mismatch`. Peer routes are not on the client API (404 there).

### Discovery and notification

A secure seed is a peer URL. The node calls `hello` with its own certificate; the handshake succeeds only with an enrolled server identity. It registers the peer under the certificate identity, with the reported gRPC address (checked by the address rule) and the host:port it actually reached as the peer endpoint. `file.added` events are forwarded to every registered peer by `POST /v1/peer/events` with the Week 6 policy (2 s deadline, 3 attempts, then a counted drop).

### Peer tokens

Each node signs its own reader tokens with the shared key: `sub` = its node ID, lifetime 2 minutes, issued per call. They are sent only after the TLS handshake has proved the server's identity (`VerifyConnection` in the client). Tokens never appear in logs.

### gRPC

The server is `grpc.NewServer(grpc.Creds(credentials.NewTLS(...)), grpc.UnaryInterceptor(Guard.Unary))`. The interceptor returns `Unauthenticated` without a verified certificate or a valid token, and `PermissionDenied` for an identity that is not enrolled, is the node itself, or differs from the token subject. `ListFiles` then compares `requester_id` with the certificate identity. The client uses `credentials.NewTLS` with the host of the dialled address as the server name, checks that the server identity is the expected peer, and checks that the response `node_id` matches it. `insecure.NewCredentials` is used only by the CW1 loopback and `insecure-lab` paths.

---

## Week 10 — Membership, Versioned Metadata and Reconciliation

Active in secure mode when the node has storage (`DATA_DIR`) and the peer listener. Diagram: `docs/cw2-architecture.png`.

### Settings

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `HEARTBEAT_INTERVAL` | `-heartbeat` | 1s | Announcement interval (50ms..10s). |
| `MEMBER_TTL` | `-member-ttl` | 4s | Expiry after the last accepted announcement (at least two heartbeats). |
| `SYNC_INTERVAL` | `-sync-interval` | 5s | Periodic anti-entropy. |
| — | `-sync-workers` | 2 | Concurrent peer reconciliations (1..8). |

With the defaults a stopped peer is reported expired 4 to 5 s after its last accepted announcement (TTL plus up to one tick). This is a scheduling expectation, not a real-time guarantee, and expiry means "not heard from", not "dead".

### Durable state (`DATA_DIR/state`, outside the file root)

| File | Content | Rule |
|---|---|---|
| `node.json` | node ID, incarnation | Incremented and synced before the first announcement. Corrupt, belonging to another node, or missing while other state exists: the node refuses to start. |
| `watermarks.json` | last accepted (incarnation, sequence) per peer | Restored and validated before any listener opens; written after each accepted announcement. |
| `versions.json` | logical clock, versioned catalogue, quarantine | Written atomically after each commit. At start-up a stored file whose size and digest match its record keeps its version; any other stored file gets a new local version; a record without a file is dropped. |

All writes use a temporary file, fsync, rename and a folder fsync.

### Membership and gossip

`POST /v1/peer/announce` (peer listener; enrolled certificate plus a reader token whose subject is that identity). Body, at most 64 KiB, unknown fields refused:

```json
{"announcement":{"id":"node-b","address":"https://node-b:9444","incarnation":2,"sequence":17},
 "grpc_advertise":"node-b:9443","candidates":[{"id":"node-c","address":"https://node-c:9444"}]}
```

| Result | Status |
|---|---|
| accepted | 200 `{"accepted":true,"candidates":[…]}` (the receiver's live members, at most 32) |
| `announcement.id` differs from the certificate identity | 403 `identity_mismatch` |
| (incarnation, sequence) not above the stored watermark | 409 `stale_announcement`; liveness is not refreshed |
| malformed, over 64 KiB, more than 32 candidates, zero counters, non-https address | 400 `invalid_announcement` |
| roster full (more identities than the allow-list) | 403 `membership_full` |

A peer becomes a member only by its own direct announcement. Seeds and gossip candidates are addresses to try: a seed is first asked `hello` to prove which identity answers there, and a candidate is contacted only through a client that completes the handshake with that identity alone. On joining, the peer is registered (with its gRPC address) and `peer.joined` is published; on expiry it is marked offline, `peer.expired` is published, and its last address returns to the candidate list so a restarted peer is found again. Watermarks are kept after expiry and across restarts, so an old captured announcement can never make a peer live again.

### Versioned catalogue and conflict rule

Each file has `(version, writer_id)`. A local write takes `version = max observed + 1` (`syncstate.NextVersion`, which refuses to overflow). Ordering: higher version wins, then the lexicographically larger writer ID. Equal writer and version with a different size or digest is an equivocation: nothing is installed, the local file is kept, and both records are kept in the quarantine list (`GET /v1/sync`). The rule is deterministic, so all nodes choose the same winner from the same records, but a losing concurrent edit is discarded (no conflict archive in this baseline). Deletion is out of scope.

`GET /v1/peer/catalog` (peer listener) returns `{"node_id","files":[{name,size,sha256,version,writer_id}]}`, at most 4096 records and 2 MiB.

### Reconciliation

1. Work is queued per peer (bounded queue of 128, duplicates merged) by a `peer.file.added` event, by a peer joining, and every `SYNC_INTERVAL` for each live member.
2. A worker fetches the catalogue with the node timeout, validates it (`node_id` must be the peer), and runs `syncstate.PlanWithConflicts` against a snapshot of the local catalogue.
3. For each winner it takes the per-name lock, re-reads the current version and drops the proposal if it no longer wins, then runs `transfer.Fetch` (https only, host equal to the member's authenticated address, no redirects, 30 s deadline, exact size and SHA-256 through `Store.Put`), and only after the bytes are committed installs the version record. The lock is held through the transfer; local uploads of the same name take the same lock. No global lock is held during network I/O.
4. `file.synced` is published. A failed transfer leaves the previous file and version unchanged. A failing peer is backed off (1 s doubling to 30 s). Workers stop when the node context ends; an in-flight transfer is cancelled and its temporary file removed.

Per-name locking can delay an upload of the same name behind a slow transfer; the transfer deadline bounds that wait.

### Client API views

`GET /v1/membership` (reader): incarnation, current sequence, live members with incarnation, sequence and age, candidates, watermarks and counters. `GET /v1/sync` (reader): clock, versioned files, quarantine and counters.

## Final integration — Diagnostic snapshot

`GET /v1/diagnostics` (reader role in secure mode; `GET` and `HEAD` only, other methods get 405) returns one detached JSON snapshot. It contains no tokens, keys or file content.

| Field | Meaning | Source |
|---|---|---|
| `node_id`, `uptime_seconds` | identity and time since start | configuration, process clock |
| `peers.known`, `peers.available`, `peers.list[]` | peers this node knows and whether each is available. In cluster mode a member is available while its last accepted announcement is younger than `MEMBER_TTL` (`last_seen_ms_ago`, `incarnation`); without the cluster it is the registry status from the last contact | membership table / peer registry |
| `files.stored`, `files.bytes` | committed files and their total size | catalogue rebuilt from the store |
| `events.published`, `delivered`, `dropped`, `publish_failed` | events accepted by the bus, queue deliveries, drops on full subscriber queues, publishes refused (bus closed) | event hub |
| `events.forward_sent`, `forward_retried`, `forward_dropped` | peer notifications sent, retried and given up | Forward worker |
| `membership.*` (cluster mode) | incarnation, candidates, joined, expired, replay_rejected, identity_rejected | membership counters |
| `transfers.*` (cluster mode) | fetched, failed (transfer rejected or broken; previous file kept), sync_runs, sync_failed, equivocations, quarantined | reconciliation counters |

The same counters remain available in their own views (`/v1/peers`, `/v1/files`, `/v1/events`, `/v1/membership`, `/v1/sync`). Every node also writes structured JSON logs to standard output (`docker compose logs`): events (audit consumer), dropped events, joins, expiries, replays, transfer failures with the reason, start-up refusals and `shutdown completed in …`. `/healthz` stays public and reports local readiness only.

---

## Cross-cutting limitations

The prototype demonstrates several communication approaches, but it has limitations that should be considered when interpreting its results.

- The supplied configuration uses loopback addresses for local coursework testing.
- Outside the secure cluster profile, peer registration is manual and stored in each node's local registry.
- Without `-data`, the file catalogue stores metadata rather than file contents (Week 7 adds storage).
- The message inbox is in memory and does not retain messages after a process restart.
- UDP does not guarantee delivery or ordering.
- Outside secure mode, request IDs and node IDs support correlation but do not authenticate a peer.
- TLS, JWT roles and mutual TLS apply only in `SECURITY_MODE=required`. The loopback CW1 mode and the `insecure-lab` Compose profile have no authentication.
- Test results apply to the commands and cases actually run and do not prove that every possible network failure has been handled.

These limitations define the scope of the coursework prototype and identify areas that could be improved in a more complete distributed application.

## Sources and evidence

This document describes the REST, TCP, UDP and gRPC interfaces implemented in the coursework project. Verification summaries are based on the corresponding weekly evidence records and the commands and results recorded there.

The project source, Protocol Buffers definition and supplied run scripts should be used to confirm implementation-specific details, including request validation, size limits, error mappings and port configuration.

ChatGPT assisted with reviewing and improving the documentation wording. The student remains responsible for checking the document against the submitted implementation, understanding the design decisions and following the module's AI-use disclosure requirements.
