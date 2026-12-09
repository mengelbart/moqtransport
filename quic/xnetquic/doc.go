// Package xnetquic implements [quic.Connection] on top of golang.org/x/net/quic.
//
// The implementation is not at parity with [quicgo] and has the following
// limitations, mostly inherited from golang.org/x/net/quic:
//
//   - No datagram support. MoQT requires QUIC datagrams, so this package does
//     not implement a complete MoQT transport. SendDatagram and
//     ReceiveDatagram always return [quic.ErrDatagramSupportDisabled], which
//     closes the session unless it was created with
//     [moqtransport.WithOptionalDatagrams]. Such sessions work with subgroup
//     streams, but publishing objects as datagrams fails, and the peer is told
//     that it cannot send datagrams either.
//   - Stop ignores the given error code. golang.org/x/net/quic always sends
//     STOP_SENDING with code 0.
//   - Close on a send stream sends FIN and returns immediately, like quic-go.
//     It does not wait for the peer to acknowledge the data, so it never
//     reports a delivery failure.
//   - Every Write is flushed immediately, so data written in many small pieces
//     may be sent in more, smaller packets than with quic-go.
//   - golang.org/x/net/quic has a single accept queue for all stream types.
//     A goroutine sorts accepted streams into bidirectional and unidirectional
//     streams. A peer stream of one type waits until the previous stream of
//     that type was accepted, and no stream of the other type is delivered
//     meanwhile.
//
// With Go 1.26, the [crypto/tls.Config] passed to golang.org/x/net/quic must set
// MinVersion to [crypto/tls.VersionTLS13]. Otherwise the TLS handshake fails to
// start and golang.org/x/net/quic drops the connection without reporting an
// error, so the peer only sees a handshake timeout.
//
// [moqtransport.WithOptionalDatagrams]: https://pkg.go.dev/github.com/mengelbart/moqtransport#WithOptionalDatagrams
// [quicgo]: https://pkg.go.dev/github.com/mengelbart/moqtransport/quic/quicgo
package xnetquic
