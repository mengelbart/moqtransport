package wire

import (
	"errors"
	"fmt"
	"io"

	"github.com/mengelbart/moqtransport/varint"
)

var ErrControlMessageTooLarge = errors.New("control message exceeds maximum size")

type Appender struct {
	writer                io.Writer
	version               uint64
	maxControlMessageSize func() uint64
}

type AppenderOption func(*Appender)

// WithAppenderMaxControlMessageSize sets a dynamic limit on control message
// body length. Messages exceeding the limit are rejected before writing.
func WithAppenderMaxControlMessageSize(fn func() uint64) AppenderOption {
	return func(a *Appender) {
		a.maxControlMessageSize = fn
	}
}

func NewAppender(w io.Writer, version uint64, opts ...AppenderOption) *Appender {
	a := &Appender{
		writer:  w,
		version: version,
	}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

func (a *Appender) Write(msg ControlMessage) error {
	buf := make([]byte, 0, 4096)

	// An object payload follows the serialized message, which carries only its
	// length.
	var payload []byte

	switch m := msg.(type) {
	case *SubgroupObject:
		// Objects on a subgroup stream are written without type and length.
		m.PayloadLength = uint64(len(m.Payload))
		payload = m.Payload
	case *FetchObject:
		// A fetch object carries its serialization flags in place of a type.
		buf = varint.Append(buf, uint64(msg.Type()))
		m.PayloadLength = uint64(len(m.Payload))
		payload = m.Payload
	case *SubgroupHeader, *FetchHeader, *Padding:
		// Data stream headers are written with a type but without a length.
		buf = varint.Append(buf, uint64(msg.Type()))
	default:
		return a.writeControlMessage(buf, msg)
	}

	buf, err := a.serializeMessage(buf, msg)
	if err != nil {
		return err
	}
	buf = append(buf, payload...)
	return a.writeBuffer(buf)
}

func (a *Appender) WriteObjectHeader(msg ControlMessage) error {
	if _, ok := msg.(*SubgroupObject); !ok {
		return fmt.Errorf("message carries no object payload: %T", msg)
	}
	buf, err := a.serializeMessage(make([]byte, 0, 64), msg)
	if err != nil {
		return err
	}
	return a.writeBuffer(buf)
}

func (a *Appender) writeControlMessage(buf []byte, msg ControlMessage) error {
	var reason string
	switch m := msg.(type) {
	case *RequestError:
		reason = m.ErrorReason
	case *PublishDone:
		reason = m.ErrorReason
	}
	if len(reason) > maxReasonPhraseLength {
		return fmt.Errorf("%w: reason phrase length %d > %d", ErrFieldLengthExceeded, len(reason), maxReasonPhraseLength)
	}
	body, err := a.serializeMessage(buf, msg)
	if err != nil {
		return err
	}
	if a.maxControlMessageSize != nil {
		if limit := a.maxControlMessageSize(); uint64(len(body)) > limit {
			return fmt.Errorf("%w: %d > %d", ErrControlMessageTooLarge, len(body), limit)
		}
	}

	hdr := make([]byte, 0, 16+len(body))
	hdr = varint.Append(hdr, uint64(msg.Type()))
	hdr = varint.Append(hdr, uint64(len(body)))
	hdr = append(hdr, body...)

	return a.writeBuffer(hdr)
}

func (a *Appender) serializeMessage(buf []byte, msg ControlMessage) ([]byte, error) {
	switch a.version {
	case 23:
		buf = msg.append_v23(buf)
	default:
		return nil, fmt.Errorf("unsupported version: %d", a.version)
	}
	return buf, nil
}

func (a *Appender) writeBuffer(buf []byte) error {
	n, err := a.writer.Write(buf)
	if err != nil {
		return err
	}
	if n != len(buf) {
		return fmt.Errorf("failed to write complete message")
	}
	return nil
}
