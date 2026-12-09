package xnetquic

import (
	"context"

	"github.com/mengelbart/moqtransport/quic"
	xquic "golang.org/x/net/quic"
)

type connection struct {
	ctx         context.Context
	conn        *xquic.Conn
	perspective quic.Perspective
	bidiStreams chan *xquic.Stream
	uniStreams  chan *xquic.Stream
}

func NewServer(conn *xquic.Conn) quic.Connection {
	return New(conn, quic.PerspectiveServer)
}

func NewClient(conn *xquic.Conn) quic.Connection {
	return New(conn, quic.PerspectiveClient)
}

func New(conn *xquic.Conn, perspective quic.Perspective) quic.Connection {
	ctx, cancel := context.WithCancel(context.Background())
	c := &connection{
		ctx:         ctx,
		conn:        conn,
		perspective: perspective,
		bidiStreams: make(chan *xquic.Stream),
		uniStreams:  make(chan *xquic.Stream),
	}
	go func() {
		conn.Wait(context.Background()) //nolint:errcheck
		cancel()
	}()
	go c.accept()
	return c
}

// accept demultiplexes x/net/quic's single accept queue into bidi and uni streams.
func (c *connection) accept() {
	for {
		s, err := c.conn.AcceptStream(c.ctx)
		if err != nil {
			return
		}
		ch := c.bidiStreams
		if s.IsReadOnly() {
			ch = c.uniStreams
		}
		select {
		case ch <- s:
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *connection) AcceptStream(ctx context.Context) (quic.Stream, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	case s := <-c.bidiStreams:
		return &Stream{stream: s}, nil
	}
}

func (c *connection) AcceptUniStream(ctx context.Context) (quic.ReceiveStream, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	case s := <-c.uniStreams:
		return &ReceiveStream{stream: s}, nil
	}
}

func (c *connection) OpenStream() (quic.Stream, error) {
	return c.OpenStreamSync(c.ctx)
}

func (c *connection) OpenStreamSync(ctx context.Context) (quic.Stream, error) {
	s, err := c.conn.NewStream(ctx)
	if err != nil {
		return nil, err
	}
	return &Stream{stream: s}, nil
}

func (c *connection) OpenUniStream() (quic.SendStream, error) {
	return c.OpenUniStreamSync(c.ctx)
}

func (c *connection) OpenUniStreamSync(ctx context.Context) (quic.SendStream, error) {
	s, err := c.conn.NewSendOnlyStream(ctx)
	if err != nil {
		return nil, err
	}
	return &SendStream{stream: s}, nil
}

func (c *connection) SendDatagram([]byte) error {
	return quic.ErrDatagramSupportDisabled
}

func (c *connection) ReceiveDatagram(context.Context) ([]byte, error) {
	return nil, quic.ErrDatagramSupportDisabled
}

func (c *connection) CloseWithError(code uint64, reason string) error {
	c.conn.Abort(&xquic.ApplicationError{
		Code:   code,
		Reason: reason,
	})
	return nil
}

func (c *connection) Context() context.Context {
	return c.ctx
}

func (c *connection) Protocol() quic.Protocol {
	return quic.ProtocolQUIC
}

func (c *connection) ApplicationProtocol() quic.ApplicationProtocol {
	return quic.ApplicationProtocol(c.conn.ConnectionState().NegotiatedProtocol)
}

func (c *connection) Perspective() quic.Perspective {
	return c.perspective
}
