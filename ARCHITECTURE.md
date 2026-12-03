# Architecture

This document is a map of the `moqtransport` codebase for new contributors. It
explains how the code is layered, where each protocol concept lives, and how
data flows through a session. It assumes basic familiarity with QUIC and with
the [MoQ Transport draft](https://datatracker.ietf.org/doc/draft-ietf-moq-transport/).

The implementation currently targets **draft-18** (ALPN `moqt-18`). Only a slice
of the protocol is wired up at the session level, see [What is
implemented](#what-is-implemented).

## Layers

```
 application (examples/date, your code)
        │  Session, Handler, Subscribe, IncomingSubscribeRequest, Subgroup, Object
        ▼
 moqtransport            (root package: session logic, request state machines)
        │  wire.Parser / wire.Appender, typed message structs
        ▼
 internal/wire           (message definitions, encoding and decoding)
        │  varint
        ▼
 quic                    (Connection / Stream interfaces)
        │
        ├── quic/quicgo           adapter for quic-go
        └── quic/webtransportgo   adapter for webtransport-go
```

Each layer only depends on the ones below it. The root package never imports
quic-go or webtransport-go directly, it talks to the `quic.Connection`
interface. That interface is also what the unit tests mock.

## Directory tour

| Path | What it contains |
| --- | --- |
| `session.go` | `Session`: setup, stream accept loops, demultiplexing, request ID checks, track alias table, `Subscribe`, `GoAway`. Start here. |
| `handler.go` | `Handler` interface the application implements to receive peer initiated events. |
| `local_control_stream.go` | Our outgoing control stream. Serializes writes and holds them until SETUP is out. |
| `remote_control_stream.go` | The peer's control stream. Reads GOAWAY, everything else is a protocol violation. |
| `outgoing_subscribe_request.go` | Subscriber side of SUBSCRIBE: response handling, object buffer, `ReadObject`, PUBLISH_DONE stream accounting and teardown. |
| `incoming_subscribe_request.go` | Publisher side of SUBSCRIBE: `Accept`, `Reject`, `Redirect`, `GoAway`, `OpenSubgroup`, `SendDatagram`, `Close`. |
| `subgroup.go` | Publisher side data stream: `Subgroup` and `ObjectWriter`. |
| `subgroup_stream.go` | Subscriber side data stream: parses objects off a subgroup stream and hands them to the subscription. |
| `track_entry.go` | Per track alias state that binds incoming data to a subscription, including buffering before SUBSCRIBE_OK arrives. |
| `object.go` | Public `Object` type and `ObjectStatus`. |
| `errors.go` | Public error types (`SessionError` lives in `session.go`) and all spec error code constants. |
| `request_id.go` | Request ID generator (even IDs for clients, odd for servers). |
| `session_helpers.go` | SETUP option validation (PATH). |
| `logging.go` | Package logger, controlled by the `MOQ_LOG_LEVEL` env var (`debug`, `info`, `warn`, `error`). |
| `mockgen.go` | `go:generate` directives for the `mock_*_test.go` files. |
| `internal/wire/` | Every message on the wire. See [The wire layer](#the-wire-layer). |
| `wiregen/` | Code generator that writes the `*_v18.go` codec files in `internal/wire`. |
| `varint/` | MoQT variable length integer encoding. |
| `quic/` | Transport interfaces plus the two adapters. |
| `integrationtests/` | End to end tests that run a client and server session over real QUIC and WebTransport on loopback. |
| `examples/date/` | Runnable publisher/subscriber example. |

## The transport abstraction (`quic/`)

`quic.Connection` exposes what MoQT needs from a QUIC connection or a
WebTransport session: open and accept bidi and uni streams, send and receive
datagrams, close with an error code, plus three properties the session relies
on:

- `Protocol()` (QUIC or WebTransport). Raw QUIC carries the path in the SETUP
  PATH option, WebTransport carries it in the HTTP request, so SETUP differs.
- `Perspective()` (client or server). Decides request ID parity and which side
  may send redirect or GOAWAY URIs.
- `ApplicationProtocol()`. The negotiated ALPN, mapped to a draft version
  number. The session refuses to start if it is unknown.

The adapters in `quic/quicgo` and `quic/webtransportgo` are thin wrappers.
Applications create the underlying connection themselves and wrap it with
`quicgo.NewServer/NewClient` or `webtransportgo.NewServer/NewClient`.

## The session (`session.go`)

### Creation

`NewSession(conn, path, opts...)`:

1. Reads the draft version from the ALPN.
2. Applies options (`WithHandler`, buffer sizes, PUBLISH_DONE timeout).
3. Opens the local control stream (a uni stream).
4. Starts four goroutines: `sendSetup`, `readUniStreams`, `readBidiStreams`
   and `readDatagrams`.

All long lived goroutines are tracked by `Session.wg`. Goroutines started after
creation go through `goTracked`, which refuses to start once the session is
closed. `CloseWithError` cancels the session context, closes the connection and
waits for the WaitGroup. `goleak_test.go` checks that tests leave no
goroutines behind, so keep every goroutine tracked.

### Stream mapping

In draft-18 each kind of traffic has its own stream type. This is the most
important thing to understand when navigating the code:

| Stream | Opened by | Carries | Handled in |
| --- | --- | --- | --- |
| Control stream (uni, one per direction) | each side | SETUP first, then GOAWAY | `local_control_stream.go`, `remote_control_stream.go` |
| Request stream (bidi, one per request) | requester | SUBSCRIBE, then SUBSCRIBE_OK / REQUEST_ERROR / PUBLISH_DONE / GOAWAY / ... | `handleBidiStream`, `*_subscribe_request.go` |
| Data stream (uni, one per subgroup) | publisher | SUBGROUP_HEADER followed by objects | `subgroup.go` (send), `subgroup_stream.go` (receive) |
| Datagram | publisher | one object each | `IncomingSubscribeRequest.SendDatagram`, `Session.readDatagrams` |

There is no single shared control stream for requests. Every request opens its
own bidi stream and its lifetime is the request's lifetime.

### Incoming uni streams

`handleUniStream` peeks the first varint to tell a control stream (type
`0x2f00`, SETUP) from a data stream, because some type code points overlap
between stream types. It then creates a `wire.Parser` for that stream type and
dispatches on the first message:

- `Setup`: validates the PATH option and installs the `remoteControlStream`.
- `SubgroupHeader`: waits until the track alias is bound to a subscription
  (`waitForReceiver`), then reads objects via `subgroupStream.read`.
- `Padding`, `FetchHeader`: drained and ignored.

### Incoming bidi streams

`handleBidiStream` parses the first message, validates its request ID (parity
and uniqueness via `validatePeerRequestID`), rejects it with GOING_AWAY if we
already sent GOAWAY, and dispatches by type. Only `Subscribe` is handled: it
becomes an `IncomingSubscribeRequest` and is passed to
`Handler.HandleSubscribe`. All other request types are answered with
REQUEST_ERROR NOT_SUPPORTED via `rejectRequest`.

### Track aliases

Data streams and datagrams identify their subscription only by track alias,
which the publisher assigns in SUBSCRIBE_OK. Data can arrive before
SUBSCRIBE_OK. `Session.tracks` maps alias to `trackEntry`:

- Data for an unknown alias creates a pending entry. Datagrams are buffered
  (`WithMaxPendingObjects`), subgroup streams block in `waitForReceiver`.
- SUBSCRIBE_OK calls `bindTrackAlias`, which flushes buffered objects and
  unblocks waiting streams.
- Too many pending aliases (`WithMaxPendingTracks`) closes the session.
- `removeReceiver` drops the entry when the subscription ends.

`objectReceiver` (in `track_entry.go`) is the interface a subscription
implements to receive objects. `OutgoingSubscribeRequest` is the only
implementation today.

### Errors and shutdown

There are three error levels, mirroring the spec:

- **Session errors** (`SessionError`, `ErrorCode*`): protocol violations close
  the whole session via `closeWithError`. `closeOnError` is the variant that
  ignores errors raised while the session is already shutting down.
- **Request errors** (`RequestError`, `RequestErrorCode*`): REQUEST_ERROR on a
  request stream, including redirects and retry intervals.
- **Stream resets** (`StreamResetErrorCode*`): used for RESET_STREAM and
  STOP_SENDING on individual streams.

`PublishDone` is also an `error`. `ReadObject` returns it once the publisher
ended the subscription.

## Subscribe flow

### Subscriber side (`OutgoingSubscribeRequest`)

1. `Session.Subscribe` allocates a request ID, opens a bidi stream, writes
   SUBSCRIBE and starts `readMessages` in a tracked goroutine.
2. `Subscribe` blocks on the `response` channel until SUBSCRIBE_OK (binds the
   track alias, returns the request) or REQUEST_ERROR (returns `*RequestError`).
3. The application calls `ReadObject` in a loop. Objects come from the
   `buffer` channel, fed by `push` from data streams and datagrams.
4. On PUBLISH_DONE, `setPublishDone` records the announced stream count.
   `awaitTeardown` waits until that many data streams have arrived and ended
   (`accountStreams`), or `WithPublishDoneTimeout` expires, then drops the
   state. `ReadObject` then returns the `*PublishDone`.
5. `Close` cancels the request stream and stops all of its data streams.

### Publisher side (`IncomingSubscribeRequest`)

1. `Handler.HandleSubscribe` receives the request. The handler must answer
   with `Accept(trackAlias)`, `Reject`, `RejectRetry` or `Redirect`.
2. After `Accept`, the application sends data with `OpenSubgroup` (returns a
   `Subgroup`) or `SendDatagram` / `SendDatagramStatus`.
3. `Close(status, reason)` sends PUBLISH_DONE with the number of data streams
   opened and finishes the request stream. It fails while subgroups are open.
4. If the subscriber resets the request stream, `cancelled` resets all open
   subgroups and cancels `Context()`.

### Flow control on received objects

An `Object` received on a subgroup stream reads its payload directly from the
QUIC stream (`wire.Parser` hands out a bounded `payloadReader`). The stream
reader blocks until the object is released, either by `Object.Close` or by the
next `ReadObject` call. This propagates backpressure to QUIC flow control
instead of buffering payloads in memory. Datagram objects are copied and
never block. If the buffer is full, they are dropped.

### Sending objects (`subgroup.go`)

`Subgroup.OpenObject(id, length)` writes the object header immediately and
streams the payload as it is written to the `ObjectWriter`.
`Subgroup.BufferObject(id)` buffers the payload until `Close`, for when the
length is not known up front. Object IDs are delta encoded on the wire, so they
must strictly increase within a subgroup.

## GOAWAY

GOAWAY exists at two levels:

- **Session level**, on the control stream: `Session.GoAway` sends it,
  `remoteControlStream` receives it and calls `Handler.HandleGoAway`.
  After sending, new incoming requests are rejected with GOING_AWAY.
- **Request level**, on a request stream: `GoAway` on either request type
  sends it. The receiving side calls the handler registered with
  `WithGoAwayHandler` (subscriber) or `OnGoAway` (publisher).

The wire layer has two structs for this (`GoAwayCtrl`, `GoAwayReq`) because the
fields differ per stream type. No timers run in the library, the application is
responsible for closing after the announced timeout.

## The wire layer

`internal/wire` knows nothing about session state. It turns bytes into typed
structs and back.

### Message definitions

- `wire.go` declares the control and request messages as structs with `proto`
  struct tags describing their wire encoding.
- `subgroup_header.go`, `subgroup_object.go`, `datagram_object.go`,
  `fetch_object.go` define data plane messages. Their type field encodes flags
  (end of group, default priority, subgroup ID mode, ...), exposed as methods.
- `parameters.go`, `key_value_pair.go`, `setup_options.go`, `location.go`
  hold shared building blocks: message parameters (with per message scope
  rules), delta encoded key value pairs, setup options and `Location`.
- `control_message.go` lists all type code points and the `ControlMessage`
  interface every message implements.

### Generated codecs

Every `*_v18.go` file is generated by `wiregen` from the `proto` tags. Do not
edit them by hand. To change a message, edit its struct and regenerate:

```shell
go run ./wiregen -dir ./internal/wire/
```

Supported tag kinds include `varint`, `byte`, `bool`, `tlv_bytes`,
`tlv_string`, `ntlv_bytes` (namespace tuples), `remaining_bytes`, `message`
(nested struct), `param_list`, `kvp_list_tlv` and `kvp_list_remaining`. A
field can be made conditional with `if=method` or `if=!method`, which calls a
boolean method on the struct (see `Fetch`, `RequestError`, `DatagramObject`).
A struct with no tagged fields can opt in with a `// wiregen:message` comment
(see `Padding`). Cross field rules the tags cannot express go in a
`validate()` method, which the parser calls after decoding.

The `_v18` suffix and the `switch version` in `parseMessage` and
`Appender.serializeMessage` are where a new draft version would plug in.

### Parser and Appender

- `wire.Parser` (`parser.go`) is created per stream with a `StreamType`
  (control, request or data). For control and request streams it reads
  `type, 16 bit length, body` and checks the body was consumed exactly. Which
  struct a type maps to depends on the stream type. For data streams it reads
  the header once and then switches to an object parser for the rest of the
  stream.
- `reader.go` holds the bounded readers that turn a short message into
  `io.ErrUnexpectedEOF`, so `io.EOF` always means the stream ended cleanly
  between messages.
- `wire.Appender` (`appender.go`) serializes a message and writes it in one
  call. `WriteObjectHeader` writes only an object header so the payload can be
  streamed afterwards.

## Testing

- **Unit tests** in the root package (`session_*_test.go`, `subgroup_test.go`)
  drive a `Session` against gomock mocks of `quic.Connection` and streams.
  Regenerate mocks with `go generate ./...` after changing the `quic`
  interfaces or `Handler`.
- **Wire tests** in `internal/wire` cover round trips and malformed input per
  message.
- **Integration tests** in `integrationtests/` run every scenario over both
  QUIC and WebTransport (`forEachTransport`). Add a test here when a feature
  touches real stream behavior.
- `goleak_test.go` fails tests that leak goroutines.

CI (`.github/workflows/go.yml`) runs `golangci-lint` and `go test -race ./...`.
Run the same locally before sending changes.

## What is implemented

At the session level:

- SETUP exchange and PATH option
- SUBSCRIBE, SUBSCRIBE_OK, REQUEST_ERROR (including redirect and retry)
- PUBLISH_DONE with stream count accounting
- Subgroup data streams and datagrams, send and receive
- GOAWAY on control and request streams
- Request ID validation

Defined in `internal/wire` but not handled by the session yet (rejected with
NOT_SUPPORTED or ignored): PUBLISH, FETCH, TRACK_STATUS, PUBLISH_NAMESPACE,
SUBSCRIBE_NAMESPACE, SUBSCRIBE_TRACKS, REQUEST_UPDATE, fetch data streams, and
most SUBSCRIBE parameters. A new request type will usually need a pair of
files modeled on `incoming_subscribe_request.go` and
`outgoing_subscribe_request.go`, a case in `handleBidiStream`, and a method on
`Session` to initiate it.
