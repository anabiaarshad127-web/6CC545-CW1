# CW2 API and Protocol Documentation

## 1. Purpose and scope

This document describes the HTTP APIs, gRPC service and communication protocols implemented for Coursework 2 (CW2), covering Weeks 6–10.

The implementation extends the existing file catalogue and gRPC service with event notifications, file transfer, peer communication, secure deployment, persistent membership and file reconciliation.

The document describes the implemented interfaces. It does not claim that features outside the current implementation are supported.

## 2. Communication overview

The application uses the following communication methods:

| Interface | Purpose |
|---|---|
| HTTP/HTTPS | Client API, file operations, health checks and cluster information |
| Peer HTTPS with mTLS | Authenticated communication between nodes |
| gRPC with TLS/mTLS in secure mode | Remote file-catalogue requests |
| JSON | HTTP request and response bodies |
| Protocol Buffers | gRPC request and response messages |

In secure deployment, the public client API and peer communication use separate HTTPS listeners. The peer listener is not intended to be a public client interface.

## 3. HTTP API

### 3.1 Health endpoint

**Endpoint:** `GET /healthz`

Returns the node's health and readiness information.

The endpoint reports whether the node is ready to serve requests. It can return HTTP 503 while the node is not ready or is shutting down.

In secure mode, this endpoint is public and does not require a JWT.

### 3.2 Client API endpoints

The following client-facing routes are registered by the application:

| Endpoint | Purpose |
|---|---|
| `/v1/peers` | Returns information about registered peers |
| `/v1/remote-files` | Provides access to remote file metadata |
| `/v1/events` | Returns recent event information and statistics |
| `/v1/files` | Lists files in the local catalogue |
| `/v1/files/{name}` | Uploads, downloads or checks a local file |

The exact supported methods depend on the endpoint. The local file operations are described below.

### 3.3 File catalogue

**Endpoint:** `GET /v1/files`

Returns the local file catalogue.

The catalogue contains file metadata rather than file contents.

### 3.4 File upload, download and metadata checks

**Endpoint:** `/v1/files/{name}`

Supported methods:

| Method | Purpose |
|---|---|
| `PUT` | Uploads or replaces a file |
| `GET` | Downloads a file |
| `HEAD` | Returns file headers without the file body |

An upload uses the following headers:

- `Content-Length`: declares the size of the uploaded file.
- `X-Content-SHA256`: provides the expected SHA-256 digest.

The server validates the file name, declared size and SHA-256 value. It verifies the uploaded content before accepting the file into storage.

Successful uploads return:

- HTTP 201 when a new file is created.
- HTTP 200 when an existing file is replaced.

The JSON response includes file metadata and event delivery information.

Other implemented responses include:

| Status | Meaning |
|---|---|
| 400 | Invalid file name or SHA-256 value |
| 405 | Unsupported HTTP method |
| 408 | Request cancelled |
| 411 | Content-Length is missing |
| 413 | Upload exceeds the permitted size |
| 422 | File integrity check failed |
| 500 | Storage or catalogue operation failed |

A successful download returns the file content with headers including `Content-Length` and `X-Content-SHA256`. A HEAD request returns the corresponding headers without sending the file body.

## 4. Event API and notification protocol

### 4.1 Event endpoint

**Endpoint:** `GET /v1/events`

The endpoint returns recent events and event-processing statistics.

An optional `kind` query parameter filters the returned events:

`GET /v1/events?kind=file.added`

An invalid event kind returns HTTP 400.

The response contains:

- `events`: the recent matching events.
- `stats`: event processing and forwarding statistics.

The event structure contains four fields:

| Field | Purpose |
|---|---|
| `ID` | Event identifier |
| `Kind` | Event topic |
| `Origin` | Node that produced the event |
| `Name` | Related file or peer name |

Events carry metadata only. File bodies, tokens and private keys are not included.

### 4.2 Event types

The implementation uses the following event types:

| Event type | Meaning |
|---|---|
| `file.added` | A local file commit succeeded |
| `peer.file.added` | A peer reported its own file addition |
| `peer.discovered` | A seed peer was discovered |
| `file.synced` | A verified remote file was committed locally |
| `peer.joined` | A peer became an active member |
| `peer.expired` | A peer expired after missing acceptable announcements |

A received peer file event is represented as `peer.file.added`. It is not forwarded as another local `file.added` event.

### 4.3 Event bus behaviour

The event bus provides publish/subscribe communication within a node.

Each subscriber has an independent bounded queue. Publishing does not wait for a slow subscriber. If a subscriber queue is full, the new event is dropped for that subscriber, while other subscribers can still receive it.

The event statistics report delivery, dropped events, failed publications and forwarding activity.

## 5. Peer communication API

Peer endpoints are registered on the peer HTTPS listener.

### 5.1 Peer identity check

**Endpoint:** `GET /v1/peer/hello`

This endpoint allows an enrolled peer to obtain basic information about another node.

The response includes:

| Field | Purpose |
|---|---|
| `node_id` | Identity of the responding node |
| `grpc_advertise` | Advertised gRPC address |
| `peer_url` | Advertised peer HTTPS URL |

The endpoint checks that the client certificate belongs to an enrolled peer. It does not require a bearer token because it is used during peer discovery, before the caller has obtained the peer-specific token.

### 5.2 Peer event notification

**Endpoint:** `POST /v1/peer/events`

Receives event notifications from another node.

The receiver validates the JSON request and checks that the event origin matches the identity established by the authenticated client certificate.

Accepted notifications return HTTP 202 with an `accepted` field in the JSON response.

Invalid requests or mismatched peer identities are rejected.

### 5.3 Peer file transfer

**Endpoints:**

- `GET /v1/peer/files/{name}`
- `HEAD /v1/peer/files/{name}`

These endpoints allow an authenticated peer to retrieve a file or check its metadata.

They use the peer authentication checks. The implementation does not expose a separate unauthenticated peer file server.

### 5.4 Membership announcement

**Endpoint:** `POST /v1/peer/announce`

Nodes use this endpoint to exchange membership announcements and peer candidates.

The gossip request contains:

| Field | Purpose |
|---|---|
| `announcement` | The sender's membership announcement |
| `grpc_advertise` | Advertised gRPC address |
| `candidates` | Other peer candidates known to the sender |

Each announcement contains:

| Field | Purpose |
|---|---|
| `id` | Announcing node identity |
| `address` | Peer HTTPS address |
| `incarnation` | Node incarnation number |
| `sequence` | Announcement sequence number |

The receiving node checks that the announced identity matches the authenticated peer identity. It also validates the address and announcement values.

An announcement is rejected if it is invalid, does not match the authenticated identity, is stale or exceeds membership capacity.

A successful response contains an `accepted` value and a list of peer candidates.

### 5.5 Peer catalogue

**Endpoint:** `GET /v1/peer/catalog`

Returns the peer's versioned file catalogue.

The response contains:

- `node_id`: identity of the responding node.
- `files`: versioned file metadata.

This catalogue is used by the reconciliation process to compare file versions between nodes.

## 6. Cluster information API

The following client-facing GET endpoints provide cluster information:

| Endpoint | Purpose |
|---|---|
| `GET /v1/membership` | Returns membership information and statistics |
| `GET /v1/sync` | Returns version and reconciliation status information |

The membership response includes the local node identity, incarnation, sequence, heartbeat and membership TTL. It also reports active members, candidates, stored watermarks and membership statistics.

The sync response reports version-book status and reconciliation statistics, including sync runs, fetches, failures and equivocation detection.

## 7. gRPC file catalogue service

### 7.1 Service definition

The implementation uses the existing Protocol Buffers file service:

`FileService.ListFiles(ListFilesRequest) returns (ListFilesResponse)`

The service is defined in:

`source/api/files/v1/files.proto`

The existing schema is:

- Package: `cw1.files.v1`
- Go package: `example.edu/6cc545/cw1/api/files/v1`

These names are retained from the inherited coursework interface. They have not been renamed as part of CW2.

### 7.2 Request message

`ListFilesRequest` contains:

| Field | Type | Purpose |
|---|---|---|
| `requester_id` | string | Identity claimed by the requesting node |

The service validates the requester ID.

In secure mode, the request value is not trusted by itself. The service checks that it matches the identity obtained from the verified client certificate.

### 7.3 Response messages

`ListFilesResponse` contains:

| Field | Type | Purpose |
|---|---|---|
| `files` | repeated `FileMetadata` | File catalogue entries |
| `node_id` | string | Identity of the responding node |

Each `FileMetadata` entry contains:

| Field | Type | Purpose |
|---|---|---|
| `name` | string | File name |
| `size` | int64 | File size |
| `sha256` | string | SHA-256 digest |
| `modified_unix` | int64 | Modification time as a Unix timestamp |

The service uses the node's existing catalogue and returns a snapshot of its metadata.

### 7.4 gRPC validation

The service checks the request context, requester ID and service configuration.

In secure mode:

- A verified client certificate is required.
- The certificate identity must match `requester_id`.
- Missing or invalid peer identity is rejected.

The service returns appropriate gRPC status errors for invalid arguments, unauthenticated requests, permission failures and internal configuration errors.

## 8. File versioning and conflict resolution

### 8.1 Versioned metadata

CW2 extends file metadata with version information.

The versioned record contains the existing storage metadata and two additional fields:

| Field | JSON field | Purpose |
|---|---|---|
| Version | `version` | Logical version number |
| WriterID | `writer_id` | Identity of the node that wrote the version |

The metadata is validated before it is compared or used for reconciliation.

### 8.2 Conflict ordering

The implementation compares versions using:

`(Version, WriterID)`

The higher version wins. If the versions are equal, the writer ID is compared lexicographically.

The wall clock and content hash are not used to choose a winner.

If the same writer and version contain different file sizes or SHA-256 digests, the implementation reports equivocation rather than treating the records as equivalent.

### 8.3 Version advancement

A local write receives a version one greater than the highest version already observed by that node.

The implementation rejects a version increment that would overflow the unsigned integer counter.

### 8.4 Reconciliation

The cluster reconciliation process compares versioned catalogues between live peers.

It identifies the winning version, retrieves the remote file where necessary, verifies the content and commits the accepted result locally.

A successful remote commit produces a `file.synced` event.

The implementation also records reconciliation statistics, including failed sync attempts, failed fetches and equivocation detection.

## 9. Security and authentication

### 9.1 Client API authentication

In secure mode, the client API uses JWT authentication with reader and writer roles.

The access rules are:

| Request | Required role |
|---|---|
| `GET` | Reader |
| `HEAD` | Reader |
| Other HTTP methods | Writer |
| `GET /healthz` | No JWT required |

A writer token also satisfies reader access.

JWT validation checks the token signature, permitted algorithm, issuer, audience, expiry, not-before time, subject and role.

### 9.2 Peer authentication

Peer communication uses mutual TLS.

The peer listener checks the client certificate and verifies that the certificate identity is enrolled.

For protected peer endpoints, the node also requires a reader JWT whose subject is bound to the authenticated certificate identity.

The peer hello endpoint is the exception: it requires an enrolled certificate but does not require the peer bearer token.

### 9.3 gRPC security

In secure mode, gRPC uses TLS/mTLS.

The file service binds the `requester_id` to the identity in the verified client certificate. A request cannot authenticate itself simply by supplying another node's ID in its message body.

### 9.4 Secure deployment

The secure Compose deployment uses the required security mode and separates public client access from internal peer and gRPC communication.

The internal gRPC and peer HTTPS ports are not published as public host ports in the secure deployment.

The ordinary development Compose configuration should not be treated as equivalent to the secure deployment.

## 10. Validation and operational behaviour

The implementation applies validation to file names, file sizes, SHA-256 digests, event fields, peer identities, membership announcements and versioned metadata.

It also uses bounded request bodies and bounded event queues to limit resource use.

Persistent membership state and version information support recovery after node restarts. Membership expiry removes inactive peers from the live membership view while retaining their replay-protection watermarks.

## 11. Implementation boundaries and limitations

The following boundaries are important when interpreting the implemented APIs:

- The gRPC file service returns catalogue metadata; it is not a file-content transfer service.
- Events contain metadata, not file contents or credentials.
- Membership persistence does not provide full message-history replication.
- Remote catalogue reconciliation does not mean that all live file contents are continuously replicated.
- The implementation's tested failure scenarios should not be interpreted as proof of resilience against every possible multi-node failure.
- The inherited Protocol Buffers package and Go import path retain their CW1 names.

These limitations describe the implementation and should not be interpreted as features provided by the API.

## 12. Source references

The implementation described in this document can be reviewed in:

- `source/api/files/v1/files.proto`
- `source/internal/rpcfiles/service.go`
- `source/internal/app/stage.go`
- `source/internal/app/files.go`
- `source/internal/app/events.go`
- `source/internal/events/bus.go`
- `source/internal/app/secure.go`
- `source/internal/app/cluster.go`
- `source/internal/membership/table.go`
- `source/internal/syncstate/conflict.go`
- `source/internal/security/jwt.go`

This document describes the implementation in the CW2 source tree. Any future API changes should be checked against the source code and the relevant CW2 assessment requirements.