package wire

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/mengelbart/moqtransport/varint"
)

var (
	ErrLengthMismatch      = errors.New("length mismatch")
	ErrFieldLengthExceeded = errors.New("field length exceeds maximum")
	ErrUnexpectedMessage   = errors.New("unexpected message")

	// Errors of data streams and datagrams. They map to the
	// INVALID_STREAM_HEADER, MALFORMED_OBJECT and DELTA_ENCODING_OVERFLOW
	// session termination codes.
	ErrInvalidStreamHeader   = errors.New("invalid stream header")
	ErrMalformedObject       = errors.New("malformed object")
	ErrDeltaEncodingOverflow = errors.New("delta encoding overflow")
)

type streamReader interface {
	io.Reader
	io.ByteReader
}

type StreamType uint8

const (
	StreamTypeControl StreamType = iota
	StreamTypeRequest
	StreamTypeData
)

// validator is implemented by messages with well formedness rules the wire
// format alone cannot express.
type validator interface {
	validate() error
}

func parseMessage(m ControlMessage, r messageReader, version uint64) error {
	switch version {
	case 23:
		if err := m.parse_v23(r); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported version: %d", version)
	}
	if v, ok := m.(validator); ok {
		return v.validate()
	}
	return nil
}

type Parser struct {
	bounded               *boundedReader
	unbounded             *unboundedReader
	payload               *payloadReader
	version               uint64
	streamType            StreamType
	objects               objectParser
	closed                error
	maxControlMessageSize uint64
}

type ParserOption func(*Parser)

// WithParserMaxControlMessageSize sets the maximum control message body length
// accepted by the parser.
func WithParserMaxControlMessageSize(size uint64) ParserOption {
	return func(p *Parser) {
		p.maxControlMessageSize = size
	}
}

func NewParser(r io.Reader, version uint64, streamType StreamType, opts ...ParserOption) (*Parser, error) {
	switch streamType {
	case StreamTypeControl, StreamTypeRequest, StreamTypeData:
	default:
		return nil, fmt.Errorf("unknown stream type: %d", streamType)
	}
	reader := bufio.NewReader(r)
	p := &Parser{
		bounded:               &boundedReader{reader: reader},
		unbounded:             &unboundedReader{reader: reader},
		payload:               &payloadReader{reader: reader},
		version:               version,
		streamType:            streamType,
		objects:               nil,
		maxControlMessageSize: DefaultMaxControlMessageSize,
	}
	for _, opt := range opts {
		opt(p)
	}
	return p, nil
}

// SetFetchGroupOrder sets the group order of the FETCH a fetch stream
// answers, which decides the direction of the group ID deltas (Section
// 11.4.1.1). It must be called after the FETCH_HEADER and before the first
// object is read. The default is GroupOrderAscending.
func (p *Parser) SetFetchGroupOrder(order uint8) error {
	if order != GroupOrderAscending && order != GroupOrderDescending {
		return fmt.Errorf("invalid fetch group order: %d", order)
	}
	fp, ok := p.objects.(*fetchObjectParser)
	if !ok {
		return errors.New("group order set on a parser that is not reading a fetch stream")
	}
	if !fp.state.first {
		return errors.New("group order set after the first fetch object")
	}
	fp.state.groupOrder = order
	return nil
}

func (p *Parser) Read() (ControlMessage, error) {
	if p.closed != nil {
		return nil, p.closed
	}
	// The payload of the previous object is only valid until the next read, so
	// what is left of it has to go before the stream can continue.
	if err := p.payload.discard(); err != nil {
		return nil, err
	}
	p.unbounded.reset()

	if p.objects != nil {
		return p.objects.parse()
	}
	mt, err := varint.Read(p.unbounded)
	if err != nil {
		return nil, err
	}
	if p.streamType == StreamTypeData {
		return p.readDataHeader(mt)
	}

	length, err := varint.Read(p.unbounded)
	if err != nil {
		return nil, err
	}
	if length > p.maxControlMessageSize || length > math.MaxInt64 {
		return nil, fmt.Errorf("%w: %d > %d", ErrFieldLengthExceeded, length, p.maxControlMessageSize)
	}

	m, err := p.controlMessage(mt)
	if err != nil {
		return nil, err
	}

	p.bounded.reset(int64(length))
	if err := parseMessage(m, p.bounded, p.version); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) && p.bounded.budgetExceeded {
			return nil, ErrLengthMismatch
		}
		return nil, err
	}
	// A message that under-reads its body would leave the rest of it in the
	// stream and desync every message after it.
	if p.bounded.remaining() != 0 {
		if err := p.bounded.discard(); err != nil {
			return nil, err
		}
		return nil, ErrLengthMismatch
	}
	return m, nil
}

func (p *Parser) controlMessage(mt uint64) (ControlMessage, error) {
	switch p.streamType {
	case StreamTypeControl:
		switch ControlMessageType(mt) {
		case ControlMessageTypeSetup:
			return &Setup{}, nil
		case ControlMessageTypeGoAway:
			return &GoAway{}, nil
		}
	case StreamTypeRequest:
		switch ControlMessageType(mt) {
		case ControlMessageTypeGoAway:
			return &GoAway{}, nil

		case ControlMessageTypeFetch:
			return &Fetch{}, nil
		case ControlMessageTypeNamespace:
			return &Namespace{}, nil
		case ControlMessageTypeNamespaceDone:
			return &NamespaceDone{}, nil

		case ControlMessageTypePublish:
			return &Publish{}, nil
		case ControlMessageTypePublishSkipped:
			return &PublishSkipped{}, nil
		case ControlMessageTypePublishStateNotify:
			return &PublishStateNotify{}, nil
		case ControlMessageTypePublishDone:
			return &PublishDone{}, nil
		case ControlMessageTypePublishNamespace:
			return &PublishNamespace{}, nil
		case ControlMessageTypeRequestError:
			return &RequestError{}, nil
		case ControlMessageTypeRequestOk:
			return &RequestOk{}, nil
		case ControlMessageTypeRequestUpdate:
			return &RequestUpdate{}, nil

		case ControlMessageTypeSubscribe:
			return &Subscribe{}, nil
		case ControlMessageTypeSubscribeNamespace:
			return &SubscribeNamespace{}, nil
		case ControlMessageTypeSubscribeOk:
			return &SubscribeOk{}, nil
		case ControlMessageTypeSubscribeTracks:
			return &SubscribeTracks{}, nil

		case ControlMessageTypeTrackStatus:
			return &TrackStatus{}, nil
		}
	default:
		return nil, fmt.Errorf("stream type carries no control messages: %d", p.streamType)
	}
	return nil, fmt.Errorf("%w: unknown control message type: %d", ErrUnexpectedMessage, mt)
}

func (p *Parser) readDataHeader(mt uint64) (ControlMessage, error) {
	switch ControlMessageType(mt) {
	case ControlMessageTypeFetchHeader:
		m := &FetchHeader{}
		if err := parseMessage(m, p.unbounded, p.version); err != nil {
			return nil, err
		}
		p.objects = &fetchObjectParser{
			reader:  p.unbounded,
			payload: p.payload,
			version: p.version,
			state:   newFetchState(GroupOrderAscending),
		}
		return m, nil

	case ControlMessageTypePadding:
		m := &Padding{}
		p.closed = fmt.Errorf("Read called on parser after %T, which starts no object sequence", m)
		return m, nil

	default:
		m := &SubgroupHeader{
			typ: mt,
		}
		if !m.validType() {
			return nil, fmt.Errorf("%w: unknown data stream type: %d", ErrInvalidStreamHeader, mt)
		}
		if err := parseMessage(m, p.unbounded, p.version); err != nil {
			return nil, err
		}
		p.objects = &subgroupObjectParser{
			reader:        p.unbounded,
			payload:       p.payload,
			version:       p.version,
			hasProperties: m.Properties(),
		}
		return m, nil
	}
}

// objectParser reads the objects that follow a data stream header.
type objectParser interface {
	parse() (ControlMessage, error)
}

type subgroupObjectParser struct {
	reader        messageReader
	payload       *payloadReader
	version       uint64
	hasProperties bool
}

func (p *subgroupObjectParser) parse() (ControlMessage, error) {
	o := &SubgroupObject{
		hasProperties: p.hasProperties,
	}
	if err := parseMessage(o, p.reader, p.version); err != nil {
		return nil, err
	}
	p.payload.reset(int64(o.PayloadLength))
	o.PayloadReader = p.payload
	return o, nil
}

type fetchObjectParser struct {
	reader  messageReader
	payload *payloadReader
	version uint64
	state   *fetchState
}

func (p *fetchObjectParser) parse() (ControlMessage, error) {
	flags, err := varint.Read(p.reader)
	if err != nil {
		return nil, err
	}
	o := &FetchObject{
		flags: flags,
	}
	if err := parseMessage(o, p.reader, p.version); err != nil {
		return nil, err
	}
	if err := p.state.decodeObject(o); err != nil {
		return nil, err
	}
	p.payload.reset(int64(o.PayloadLength))
	o.PayloadReader = p.payload
	return o, nil
}
