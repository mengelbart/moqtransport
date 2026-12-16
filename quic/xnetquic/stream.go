package xnetquic

import (
	"errors"

	"github.com/mengelbart/moqtransport/quic"
	xquic "golang.org/x/net/quic"
)

var (
	_ quic.Stream        = (*Stream)(nil)
	_ quic.ReceiveStream = (*ReceiveStream)(nil)
	_ quic.SendStream    = (*SendStream)(nil)
)

// write writes p and flushes it, since x/net/quic buffers writes until Flush.
func write(s *xquic.Stream, p []byte) (int, error) {
	n, err := s.Write(p)
	if err != nil {
		return n, err
	}
	return n, s.Flush()
}

type Stream struct {
	stream *xquic.Stream
}

func (s *Stream) Read(p []byte) (int, error) {
	return s.stream.Read(p)
}

func (s *Stream) Write(p []byte) (int, error) {
	return write(s.stream, p)
}

// Close closes the send side of the stream without waiting for acknowledgement.
func (s *Stream) Close() error {
	s.stream.CloseWrite()
	return nil
}

func (s *Stream) Reset(code uint32) {
	s.stream.Reset(uint64(code))
}

// Stop aborts reading and sends STOP_SENDING with code 0, ignoring code.
func (s *Stream) Stop(uint32) {
	s.stream.CloseRead()
}

func (s *Stream) StreamID() uint64 {
	return uint64(s.stream.ID())
}

type ReceiveStream struct {
	stream *xquic.Stream
}

func (r *ReceiveStream) Read(p []byte) (int, error) {
	n, err := r.stream.Read(p)
	var code xquic.StreamErrorCode
	if errors.As(err, &code) {
		err = &quic.StreamError{Code: uint64(code), Remote: true, Err: err}
	}
	return n, err
}

// Stop aborts reading and sends STOP_SENDING with code 0, ignoring code.
func (r *ReceiveStream) Stop(uint32) {
	r.stream.CloseRead()
}

func (r *ReceiveStream) StreamID() uint64 {
	return uint64(r.stream.ID())
}

type SendStream struct {
	stream *xquic.Stream
}

func (s *SendStream) Write(p []byte) (int, error) {
	return write(s.stream, p)
}

// Close closes the stream without waiting for acknowledgement.
func (s *SendStream) Close() error {
	s.stream.CloseWrite()
	return nil
}

func (s *SendStream) Reset(code uint32) {
	s.stream.Reset(uint64(code))
}

func (s *SendStream) StreamID() uint64 {
	return uint64(s.stream.ID())
}
