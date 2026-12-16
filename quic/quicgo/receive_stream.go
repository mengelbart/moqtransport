package quicgo

import (
	"errors"

	"github.com/mengelbart/moqtransport/quic"
	quicgo "github.com/quic-go/quic-go"
)

var _ quic.ReceiveStream = (*ReceiveStream)(nil)

type ReceiveStream struct {
	stream *quicgo.ReceiveStream
}

// Read implements moqtransport.ReceiveStream.
func (r *ReceiveStream) Read(p []byte) (n int, err error) {
	n, err = r.stream.Read(p)
	var streamErr *quicgo.StreamError
	if errors.As(err, &streamErr) {
		err = &quic.StreamError{Code: uint64(streamErr.ErrorCode), Remote: streamErr.Remote, Err: err}
	}
	return n, err
}

// Stop implements moqtransport.ReceiveStream.
func (r *ReceiveStream) Stop(code uint32) {
	r.stream.CancelRead(quicgo.StreamErrorCode(code))
}

// StreamID implements moqtransport.ReceiveStream
func (r *ReceiveStream) StreamID() uint64 {
	return uint64(r.stream.StreamID())
}
