package moqtransport

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/mengelbart/moqtransport/quic"
	"github.com/mengelbart/moqtransport/varint"
)

var (
	errMissingPathParameter    = errors.New("missing path parameter")
	errUnexpectedPathParameter = errors.New("unexpected path parameter on WebTransport connection")
)

const (
	defaultMaxPendingObjects   = 100
	defaultMaxPendingTracks    = 16
	defaultSubscribeBufferSize = 100
	defaultPublishDoneTimeout  = 5 * time.Second

	defaultPublisherPriority uint8 = 128
)

type messageReader interface {
	Read() (wire.ControlMessage, error)
}

type messageWriter interface {
	Write(wire.ControlMessage) error
}

type streamCanceller interface {
	Reset(uint32)
	Stop(uint32)
}

type requestStream struct {
	messageReader
	messageWriter
	io.Closer
	streamCanceller
}

func (s *Session) newRequestStream(stream quic.Stream) (*requestStream, error) {
	parser, err := s.newParser(stream, wire.StreamTypeRequest)
	if err != nil {
		return nil, err
	}
	return &requestStream{parser, s.newAppender(stream), stream, stream}, nil
}

func (s *requestStream) cancel(code StreamResetErrorCode) {
	s.Reset(uint32(code))
	s.Stop(uint32(code))
}

type Option func(*Session) error

func WithHandler(handler Handler) Option {
	return func(s *Session) error {
		s.handler = handler
		return nil
	}
}

// WithMaxPendingObjects sets the number of datagram objects buffered per track
// alias that is not bound to a receiver yet. Objects over the limit are
// dropped.
func WithMaxPendingObjects(n int) Option {
	return func(s *Session) error {
		if n <= 0 {
			return fmt.Errorf("max pending objects must be greater than zero: %v", n)
		}
		s.maxPendingObjects = n
		return nil
	}
}

// WithMaxPendingTracks sets the number of unbound track aliases that may buffer
// objects or hold a blocked data stream at the same time. Exceeding it ends the
// session.
func WithMaxPendingTracks(n int) Option {
	return func(s *Session) error {
		if n <= 0 {
			return fmt.Errorf("max pending tracks must be greater than zero: %v", n)
		}
		s.maxPendingTracks = n
		return nil
	}
}

// WithSubscribeBufferSize sets the number of objects buffered in a
// subscription.
func WithSubscribeBufferSize(n int) Option {
	return func(s *Session) error {
		if n <= 0 {
			return fmt.Errorf("subscribe buffer size must be greater than zero: %v", n)
		}
		s.subscribeBufferSize = n
		return nil
	}
}

// WithPublishDoneTimeout sets how long a subscription waits for late data
// streams after PUBLISH_DONE before its state is dropped. The wait ends early
// once every stream announced in PUBLISH_DONE has ended, unless the publisher
// sent the unknown stream count.
func WithPublishDoneTimeout(d time.Duration) Option {
	return func(s *Session) error {
		if d <= 0 {
			return fmt.Errorf("publish done timeout must be greater than zero: %v", d)
		}
		s.publishDoneTimeout = d
		return nil
	}
}

// WithMaxControlMessageSize sets the maximum control message size in bytes
// this endpoint is willing to receive. Values below 65535 are rejected.
func WithMaxControlMessageSize(size uint64) Option {
	return func(s *Session) error {
		if size < wire.DefaultMaxControlMessageSize {
			return fmt.Errorf("max control message size must be at least %d: %d", wire.DefaultMaxControlMessageSize, size)
		}
		s.localMaxControlMessageSize = size
		return nil
	}
}

// WithOptionalDatagrams keeps the session open on connections without datagram
// support. MoQT requires datagrams, so by default such a session is closed.
// Datagram objects can neither be sent nor received on such a session.
func WithOptionalDatagrams() Option {
	return func(s *Session) error {
		s.optionalDatagrams = true
		return nil
	}
}

// PeerSetupOptions contains the limits advertised by the peer in SETUP.
type PeerSetupOptions struct {
	// MaxFilterRanges is the maximum number of filter ranges per request;
	// zero means no Range filters may be sent to the peer.
	MaxFilterRanges uint64
	// MaxRequestUpdates is the maximum number of outstanding updates per
	// request stream; zero means unlimited.
	MaxRequestUpdates uint64
	// MaxControlMessageSize is the maximum control message body size in bytes.
	MaxControlMessageSize uint64
}

// A Session is an endpoint of a MoQ Session session.
type Session struct {
	logger *slog.Logger

	ctx       context.Context
	cancelCtx context.CancelCauseFunc
	wg        sync.WaitGroup

	closeLock sync.Mutex
	closeErr  error

	conn       quic.Connection
	requestIDs *requestIDGenerator

	peerRequestIDsLock   sync.Mutex
	peerRequestIDs       map[uint64]struct{}
	largestPeerRequestID uint64

	goAwaySent atomic.Bool

	requestsLock sync.Mutex
	openRequests int

	controlStreamLock   sync.Mutex
	remoteControlStream *remoteControlStream
	localControlStream  *localControlStream
	remotePath          string
	peerSetupOptions    PeerSetupOptions

	handler Handler

	version uint64
	path    string

	tracksLock    sync.Mutex
	tracks        map[uint64]*trackEntry
	pendingTracks int

	publishedAliases *trackAliasAllocator

	maxPendingObjects          int
	maxPendingTracks           int
	subscribeBufferSize        int
	publishDoneTimeout         time.Duration
	localMaxControlMessageSize uint64
	peerMaxControlMessageSize  atomic.Uint64
	optionalDatagrams          bool
}

// NewSession creates a session on conn. It never closes conn: if NewSession
// returns an error, nothing has been written and the caller keeps ownership of
// conn. Once a session exists, only the session closes conn. Errors that occur
// after NewSession returned, including a failed SETUP write, are reported
// through Context.
func NewSession(conn quic.Connection, path string, options ...Option) (*Session, error) {
	version := conn.ApplicationProtocol().VersionNumber()
	if version == 0 {
		return nil, fmt.Errorf("unsupported application protocol: %q", conn.ApplicationProtocol())
	}
	logger := defaultLogger.With("perspective", conn.Perspective())
	logger.Debug("creating new session", "version", version, "path", path)

	s := &Session{
		logger:                     logger,
		wg:                         sync.WaitGroup{},
		conn:                       conn,
		requestIDs:                 newRequestIDGenerator(uint64(conn.Perspective())),
		peerRequestIDs:             make(map[uint64]struct{}),
		remoteControlStream:        nil,
		localControlStream:         nil,
		handler:                    nil,
		version:                    version,
		path:                       path,
		tracks:                     make(map[uint64]*trackEntry),
		publishedAliases:           newTrackAliasAllocator(),
		maxPendingObjects:          defaultMaxPendingObjects,
		maxPendingTracks:           defaultMaxPendingTracks,
		subscribeBufferSize:        defaultSubscribeBufferSize,
		publishDoneTimeout:         defaultPublishDoneTimeout,
		localMaxControlMessageSize: wire.DefaultMaxControlMessageSize,
		peerSetupOptions:           PeerSetupOptions{MaxControlMessageSize: wire.DefaultMaxControlMessageSize},
	}
	s.peerMaxControlMessageSize.Store(wire.DefaultMaxControlMessageSize)

	for _, opt := range options {
		if err := opt(s); err != nil {
			return nil, err
		}
	}

	ctrlStream, err := conn.OpenUniStream()
	if err != nil {
		return nil, err
	}
	s.localControlStream = newLocalControlStream(s.newAppender(ctrlStream))

	s.ctx, s.cancelCtx = context.WithCancelCause(context.Background())

	s.wg.Go(func() { s.sendSetup() })
	s.wg.Go(func() { s.readUniStreams() })
	s.wg.Go(func() { s.readBidiStreams() })
	s.wg.Go(func() { s.readDatagrams() })

	return s, nil
}

type SessionError struct {
	Code   uint64
	Reason string
	Remote bool
}

func (e *SessionError) Error() string {
	return e.Reason
}

func (e *SessionError) Is(target error) bool {
	other, ok := target.(*SessionError)
	return ok && e.Code == other.Code && e.Remote == other.Remote
}

func (s *Session) CloseWithError(code uint64, reason string) {
	s.closeWithError(&SessionError{Code: code, Reason: reason, Remote: false})
	s.wg.Wait()
}

// Context returns a context that is canceled when the session closes.
// context.Cause reports the error that closed it.
func (s *Session) Context() context.Context {
	return s.ctx
}

func (s *Session) newAppender(w io.Writer) *wire.Appender {
	return wire.NewAppender(w, uint64(s.version), wire.WithAppenderMaxControlMessageSize(s.peerMaxControlMessageSize.Load))
}

func (s *Session) newParser(r io.Reader, streamType wire.StreamType) (*wire.Parser, error) {
	return wire.NewParser(r, uint64(s.version), streamType, wire.WithParserMaxControlMessageSize(s.localMaxControlMessageSize))
}

func (s *Session) sendSetup() {
	setup := &wire.Setup{}
	if s.conn.Protocol() == quic.ProtocolQUIC {
		setup.Options = append(setup.Options, wire.KeyValuePair{
			Type:  wire.SetupOptionTypePath,
			Bytes: []byte(s.path),
		})
	}
	if s.localMaxControlMessageSize > wire.DefaultMaxControlMessageSize {
		setup.Options = append(setup.Options, wire.MaxControlMessageSizeOption(s.localMaxControlMessageSize))
	}
	if err := s.localControlStream.writeSetup(setup); err != nil {
		s.closeOnError(err)
		return
	}
	s.logger.Debug("setup message sent", "version", s.version, "path", s.path)
}

func (s *Session) closeWithError(closeErr error) bool {
	s.closeLock.Lock()
	defer s.closeLock.Unlock()
	if s.closeErr != nil {
		return false
	}
	s.closeErr = closeErr
	s.cancelCtx(closeErr)

	code := uint64(ErrorCodeInternal)
	reason := ""
	if se, ok := closeErr.(*SessionError); ok {
		code = se.Code
		reason = se.Reason
	}
	_ = s.conn.CloseWithError(code, reason)

	return true
}

// requestErrorFromWire converts a received REQUEST_ERROR and validates its
// redirect. namespaceScoped is true for requests that carry no track name. A
// non-nil SessionError is the error the caller must close the session with.
func (s *Session) requestErrorFromWire(msg *wire.RequestError, namespaceScoped bool) (*RequestError, *SessionError) {
	err := &RequestError{
		Code:          RequestErrorCode(msg.ErrorCode).normalize(),
		Reason:        msg.ErrorReason,
		RetryInterval: msg.RetryInterval,
	}
	var redirect *wire.Redirect
	for _, detail := range msg.Details {
		switch {
		case detail.Type == wire.RequestErrorDetailUnsupportedProperty && err.Code == RequestErrorCodeUnsupportedExtension:
			err.UnsupportedProperties = append(err.UnsupportedProperties, detail.Varint)
		case detail.Type == wire.RequestErrorDetailRedirect && err.Code == RequestErrorCodeRedirect:
			if redirect != nil {
				return nil, &SessionError{Code: uint64(ErrorCodeMalformedMessage), Reason: "duplicate redirect detail"}
			}
			decoded, parseErr := wire.ParseRedirectDetail(detail)
			if parseErr != nil {
				if se, ok := sessionParseError(parseErr); ok {
					return nil, se
				}
				return nil, &SessionError{Code: uint64(ErrorCodeMalformedMessage), Reason: parseErr.Error()}
			}
			redirect = &decoded
		}
	}
	if err.Code != RequestErrorCodeRedirect {
		return err, nil
	}
	if redirect == nil {
		return nil, &SessionError{Code: uint64(ErrorCodeMalformedMessage), Reason: "missing redirect detail"}
	}
	if s.conn.Perspective() == quic.PerspectiveServer && redirect.ConnectURI != "" {
		return nil, &SessionError{
			Code:   uint64(ErrorCodeRoleViolation),
			Reason: "redirect with connect URI received by server",
		}
	}
	if namespaceScoped && len(redirect.TrackName) > 0 {
		return nil, &SessionError{
			Code:   uint64(ErrorCodeInvalidField),
			Reason: "redirect with track name for namespace request",
		}
	}
	if !namespaceScoped && len(redirect.TrackName) == 0 {
		return nil, &SessionError{
			Code:   uint64(ErrorCodeProtocolViolation),
			Reason: "redirect with empty track name for track request",
		}
	}
	err.Redirect = &Redirect{
		ConnectURI: redirect.ConnectURI,
		Namespace:  redirect.TrackNamespace,
		Name:       redirect.TrackName,
	}
	return err, nil
}

// goTracked runs f in a goroutine tracked by the session WaitGroup. It reports
// an error and does not start f if the session is already closed.
func (s *Session) goTracked(f func()) error {
	s.closeLock.Lock()
	defer s.closeLock.Unlock()
	if s.closeErr != nil {
		return s.closeErr
	}
	s.wg.Go(f)
	return nil
}

// closeOnError closes the session unless it is already shutting down, in
// which case the error is expected and ignored.
func (s *Session) closeOnError(err error) {
	if s.ctx.Err() != nil {
		s.logger.Debug("ignoring error during session shutdown", "error", err)
		return
	}
	s.closeWithError(err)
}

func (s *Session) readUniStreams() {
	s.logger.Debug("starting to read uni streams")
	for {
		stream, err := s.conn.AcceptUniStream(s.ctx)
		if err != nil {
			if s.ctx.Err() != nil {
				s.logger.Debug("context canceled, stopping readUniStreams")
				return
			}
			s.closeWithError(err)
			return
		}
		s.wg.Go(func() { s.handleUniStream(stream) })
	}
}

func (s *Session) readBidiStreams() {
	s.logger.Debug("starting to read bidi streams")
	for {
		stream, err := s.conn.AcceptStream(s.ctx)
		if err != nil {
			if s.ctx.Err() != nil {
				s.logger.Debug("context canceled, stopping readBidiStreams")
				return
			}
			s.closeWithError(err)
			return
		}
		s.wg.Go(func() { s.handleBidiStream(stream) })
	}
}

func (s *Session) readDatagrams() {
	s.logger.Debug("starting to read datagrams")
	for {
		dgram, err := s.conn.ReceiveDatagram(s.ctx)
		if err != nil {
			if s.ctx.Err() != nil {
				s.logger.Debug("context canceled, stopping readDatagrams")
				return
			}
			if errors.Is(err, quic.ErrDatagramSupportDisabled) {
				if s.optionalDatagrams {
					s.logger.Debug("datagrams not supported, stopping readDatagrams")
					return
				}
				s.closeWithError(&SessionError{Code: uint64(ErrorCodeInternal), Reason: "datagrams not supported", Remote: false})
				return
			}
			s.closeWithError(err)
			return
		}
		msg := new(wire.DatagramObject)
		if err = msg.Parse(dgram); err != nil {
			if se, ok := sessionParseError(err); ok {
				s.closeWithError(se)
				return
			}
			s.closeWithError(&SessionError{Code: uint64(ErrorCodeMalformedObject), Reason: fmt.Sprintf("failed to parse datagram: %v", err), Remote: false})
			return
		}
		if msg.IsPadding() {
			s.logger.Debug("discarding padding datagram")
			continue
		}
		s.receiveDatagram(msg)
	}
}

func (s *Session) handleUniStream(stream quic.ReceiveStream) {
	s.logger.Debug("accepted new uni stream", "streamID", stream.StreamID())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		select {
		case <-ctx.Done():
		case <-s.ctx.Done():
			stream.Stop(uint32(StreamResetErrorCodeSessionClosed))
		}
	})

	// TODO: This is a hacky way to figure out the stream type before
	// creating the parser. Ideally, we wouldn't need to know the stream
	// type, because we could parse all messages based on the message type
	// given in the first varint. However, the code points currently overlap
	// so it is impossible to distinguish between some messages that can
	// only be sent on different stream types.
	br := bufio.NewReader(stream)
	firstVarint, err := peekFirstVarint(br)
	if err != nil {
		if errors.Is(err, io.EOF) && br.Buffered() > 0 {
			s.closeOnError(&SessionError{Code: uint64(ErrorCodeInvalidStreamHeader), Reason: fmt.Sprintf("truncated stream type: %v", err)})
			return
		}
		s.logger.Error("failed to peek first varint of stream", "streamID", stream.StreamID(), "error", err)
		stream.Stop(uint32(StreamResetErrorCodeInternal))
		return
	}
	typ, _, err := varint.Parse(firstVarint)
	if err != nil {
		s.closeWithError(&SessionError{Code: uint64(ErrorCodeInvalidStreamHeader), Reason: fmt.Sprintf("failed to parse first varint of stream: %v", err), Remote: false})
		return
	}
	var streamType wire.StreamType
	if typ == 0x2f00 {
		streamType = wire.StreamTypeControl
	} else {
		streamType = wire.StreamTypeData
	}
	s.logger.Debug("got stream type", "streamID", stream.StreamID(), "streamType", streamType)

	parser, err := s.newParser(br, streamType)
	if err != nil {
		s.logger.Error("failed to create parser", "streamID", stream.StreamID(), "error", err)
		stream.Stop(uint32(StreamResetErrorCodeInternal))
		return
	}
	msg, err := parser.Read()
	if err != nil {
		s.logger.Error("error while reading message", "streamID", stream.StreamID(), "error", err, "typ", typ)
		if se, ok := sessionParseError(err); ok {
			s.closeWithError(se)
			return
		}
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			code := ErrorCodeInvalidStreamHeader
			if streamType == wire.StreamTypeControl {
				code = ErrorCodeMalformedMessage
			}
			s.closeOnError(&SessionError{Code: uint64(code), Reason: fmt.Sprintf("failed to parse message: %v", err)})
		} else {
			s.closeOnError(err)
		}
		return
	}
	switch m := msg.(type) {
	case *wire.Setup:
		path, err := validatePathParameter(m.Options, s.conn.Protocol() == quic.ProtocolQUIC)
		if err != nil {
			s.closeWithError(&SessionError{Code: uint64(ErrorCodeInvalidPath), Reason: err.Error(), Remote: false})
			return
		}
		peerMaxCtrlSize, err := wire.ParseMaxControlMessageSize(m.Options)
		if err != nil {
			s.closeWithError(&SessionError{Code: uint64(ErrorCodeInvalidParameter), Reason: err.Error(), Remote: false})
			return
		}
		rcs := newRemoteControlStream(m, parser, s)
		options := PeerSetupOptions{
			MaxFilterRanges:       wire.VarintSetupOption(m.Options, wire.SetupOptionTypeMaxFilterRanges, 0),
			MaxRequestUpdates:     wire.VarintSetupOption(m.Options, wire.SetupOptionTypeMaxRequestUpdates, 0),
			MaxControlMessageSize: peerMaxCtrlSize,
		}
		if !s.setRemoteControlStream(rcs, path, options) {
			s.closeWithError(&SessionError{Code: uint64(ErrorCodeUnexpectedMessage), Reason: "duplicate control stream", Remote: false})
			return
		}
		rcs.readMessages()
	case *wire.SubgroupHeader:
		receiver, err := s.waitForReceiver(m.TrackAlias)
		if err != nil {
			return
		}
		ds := newSubgroupStream(stream, receiver, s)
		receiver.addSubgroupStream(ds)
		defer receiver.removeSubgroupStream(ds)
		ds.read(m, parser)
	case *wire.Padding:
		if _, err := io.Copy(io.Discard, br); err != nil {
			s.logger.Debug("error while discarding padding stream", "streamID", stream.StreamID(), "error", err)
		}
	case *wire.FetchHeader:
		if _, err := io.Copy(io.Discard, br); err != nil {
			s.logger.Debug("error while discarding fetch stream", "streamID", stream.StreamID(), "error", err)
		}
	default:
		// TODO
		s.closeWithError(&SessionError{Code: uint64(ErrorCodeUnexpectedMessage), Reason: fmt.Sprintf("unexpected message type: %T", m), Remote: false})
		return
	}
}

func (s *Session) setRemoteControlStream(rcs *remoteControlStream, path string, options PeerSetupOptions) bool {
	s.controlStreamLock.Lock()
	defer s.controlStreamLock.Unlock()
	if s.remoteControlStream != nil {
		return false
	}
	s.remoteControlStream = rcs
	s.remotePath = path
	s.peerSetupOptions = options
	s.peerMaxControlMessageSize.Store(options.MaxControlMessageSize)
	return true
}

// PeerSetupOptions returns the peer's limits and whether its SETUP has been
// received. Before SETUP, the limits contain the protocol defaults.
func (s *Session) PeerSetupOptions() (PeerSetupOptions, bool) {
	s.controlStreamLock.Lock()
	defer s.controlStreamLock.Unlock()
	return s.peerSetupOptions, s.remoteControlStream != nil
}

// Path returns the path the peer sent in its SETUP message. It is only
// populated for QUIC connections, since WebTransport conveys the path in the
// HTTP request instead. It is empty until the peer's SETUP has been received.
func (s *Session) Path() string {
	s.controlStreamLock.Lock()
	defer s.controlStreamLock.Unlock()
	return s.remotePath
}

func peekFirstVarint(br *bufio.Reader) ([]byte, error) {
	firstByte, err := br.Peek(1)
	if err != nil {
		return nil, err
	}

	needed := 1
	for i := 7; i >= 0; i-- {
		if (firstByte[0] & (1 << uint(i))) == 0 {
			break
		}
		needed++
	}

	return br.Peek(needed)
}

func requestIDOfMessage(msg wire.ControlMessage) (uint64, bool) {
	switch m := msg.(type) {
	case *wire.Subscribe:
		return m.RequestID, true
	case *wire.Publish:
		return m.RequestID, true
	case *wire.Fetch:
		return m.RequestID, true
	case *wire.TrackStatus:
		return m.RequestID, true
	case *wire.PublishNamespace:
		return m.RequestID, true
	case *wire.SubscribeNamespace:
		return m.RequestID, true
	case *wire.SubscribeTracks:
		return m.RequestID, true
	}
	return 0, false
}

func (s *Session) peerRequestIDParity() uint64 {
	return (uint64(s.conn.Perspective()) + 1) % 2
}

func (s *Session) validatePeerRequestID(id uint64) error {
	if id%2 != s.peerRequestIDParity() {
		return &SessionError{Code: uint64(ErrorCodeInvalidRequestID), Reason: "invalid request ID parity", Remote: false}
	}

	s.peerRequestIDsLock.Lock()
	defer s.peerRequestIDsLock.Unlock()
	if _, ok := s.peerRequestIDs[id]; ok {
		return &SessionError{Code: uint64(ErrorCodeInvalidRequestID), Reason: "duplicate request ID", Remote: false}
	}
	s.peerRequestIDs[id] = struct{}{}
	if id > s.largestPeerRequestID {
		s.largestPeerRequestID = id
	}
	return nil
}

func (s *Session) handleBidiStream(stream quic.Stream) {
	s.logger.Debug("accepted new bidi stream", "streamID", stream.StreamID())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		select {
		case <-ctx.Done():
		case <-s.ctx.Done():
			stream.Stop(uint32(StreamResetErrorCodeSessionClosed))
			stream.Reset(uint32(StreamResetErrorCodeSessionClosed))
		}
	})

	parser, err := s.newParser(stream, wire.StreamTypeRequest)
	if err != nil {
		stream.Stop(uint32(StreamResetErrorCodeInternal))
		stream.Reset(uint32(StreamResetErrorCodeInternal))
		return
	}
	msg, err := parser.Read()
	if err != nil {
		if se, ok := sessionParseError(err); ok {
			s.closeWithError(se)
		} else if errors.Is(err, io.ErrUnexpectedEOF) {
			s.closeOnError(&SessionError{Code: uint64(ErrorCodeMalformedMessage), Reason: err.Error()})
		}
		stream.Stop(uint32(StreamResetErrorCodeInternal))
		stream.Reset(uint32(StreamResetErrorCodeInternal))
		return
	}
	if requestID, ok := requestIDOfMessage(msg); ok {
		if err := s.validatePeerRequestID(requestID); err != nil {
			s.closeWithError(err)
			stream.Stop(uint32(StreamResetErrorCodeInternal))
			stream.Reset(uint32(StreamResetErrorCodeInternal))
			return
		}
		s.requestsLock.Lock()
		if s.goAwaySent.Load() {
			s.requestsLock.Unlock()
			s.rejectRequest(stream, requestID, RequestErrorCodeGoingAway, "going away")
			return
		}
		s.openRequests++
		s.requestsLock.Unlock()
		defer func() {
			if _, ok := msg.(*wire.Subscribe); !ok {
				s.requestEnded()
			}
		}()
	}

	switch m := msg.(type) {
	case *wire.TrackStatus:
		if err := wire.ValidateParameters(wire.ScopeTrackStatus, m.Parameters); err != nil {
			s.closeWithError(parameterViolation(err))
			return
		}
		s.rejectRequest(stream, m.RequestID, RequestErrorCodeNotSupported, "not supported")
	case *wire.Subscribe:
		params, err := parseSubscribeParameters(m.Parameters)
		if err != nil {
			s.requestEnded()
			s.closeWithError(parameterViolation(err))
			return
		}
		for _, p := range m.Parameters {
			switch p.Type {
			case wire.ParameterTypeFillParameters, wire.ParameterTypeSubgroupFilter,
				wire.ParameterTypeObjectIDFilter, wire.ParameterTypePriorityFilter,
				wire.ParameterTypeObjectPropertyFilter:
				s.requestEnded()
				s.rejectRequest(stream, m.RequestID, RequestErrorCodeNotSupported, "fill and range filters are not supported")
				return
			}
		}
		if s.handler == nil {
			s.requestEnded()
			return
		}
		request := newIncomingSubscribeRequest(m, params, s, &requestStream{parser, s.newAppender(stream), stream, stream})
		s.handler.HandleSubscribe(request)
		request.readMessages()
	case *wire.Publish:
		if err := wire.ValidateParameters(wire.ScopePublish, m.Parameters); err != nil {
			s.closeWithError(parameterViolation(err))
			return
		}
		s.rejectRequest(stream, m.RequestID, RequestErrorCodeNotSupported, "not supported")
	case *wire.Fetch:
		if err := wire.ValidateParameters(wire.ScopeFetch, m.Parameters); err != nil {
			s.closeWithError(parameterViolation(err))
			return
		}
		s.rejectRequest(stream, m.RequestID, RequestErrorCodeNotSupported, "not supported")
	case *wire.PublishNamespace:
		if err := wire.ValidateParameters(wire.ScopePublishNamespace, m.Parameters); err != nil {
			s.closeWithError(parameterViolation(err))
			return
		}
		s.rejectRequest(stream, m.RequestID, RequestErrorCodeNotSupported, "not supported")
	case *wire.SubscribeNamespace:
		if err := wire.ValidateParameters(wire.ScopeSubscribeNamespace, m.Parameters); err != nil {
			s.closeWithError(parameterViolation(err))
			return
		}
		s.rejectRequest(stream, m.RequestID, RequestErrorCodeNotSupported, "not supported")
	case *wire.SubscribeTracks:
		if err := wire.ValidateParameters(wire.ScopeSubscribeTracks, m.Parameters); err != nil {
			s.closeWithError(parameterViolation(err))
			return
		}
		s.rejectRequest(stream, m.RequestID, RequestErrorCodeNotSupported, "not supported")
	default:
		s.closeWithError(&SessionError{Code: uint64(ErrorCodeUnexpectedMessage), Reason: fmt.Sprintf("unexpected message type: %T", m), Remote: false})
		return
	}
}

// rejectRequest answers a request with REQUEST_ERROR and finishes the stream.
func (s *Session) rejectRequest(stream quic.Stream, requestID uint64, code RequestErrorCode, reason string) {
	s.logger.Debug("rejecting request", "streamID", stream.StreamID(), "requestID", requestID, "code", code, "reason", reason)
	appender := s.newAppender(stream)
	if err := appender.Write(&wire.RequestError{
		ErrorCode:   uint64(code),
		ErrorReason: reason,
	}); err != nil {
		stream.Reset(uint32(StreamResetErrorCodeInternal))
		return
	}
	_ = stream.Close()
}

func (s *Session) receiveDatagram(msg *wire.DatagramObject) {
	status := ObjectStatus(msg.ObjectStatus)
	if err := validateObjectStatus(status, msg.Properties); err != nil {
		s.closeWithError(err)
		return
	}
	priority := defaultPublisherPriority
	if !msg.DefaultPriority() {
		priority = msg.PublisherPriority
	}
	payload := make([]byte, len(msg.ObjectPayload))
	copy(payload, msg.ObjectPayload)
	s.pushDatagramObject(msg.TrackAlias, &Object{
		GroupID:              msg.GroupID,
		ObjectID:             msg.ObjectID,
		ForwardingPreference: ObjectForwardingPreferenceDatagram,
		PublisherPriority:    priority,
		Status:               status,
		EndOfGroup:           msg.EndOfGroup(),
		Payload:              bytes.NewReader(payload),
	})
}

func validateObjectStatus(status ObjectStatus, properties []wire.KeyValuePair) error {
	if !status.valid() {
		return &SessionError{
			Code:   uint64(ErrorCodeInvalidObjectStatus),
			Reason: fmt.Sprintf("unknown object status: %v", uint64(status)),
		}
	}
	if status != ObjectStatusNormal && len(properties) > 0 {
		return &SessionError{
			Code:   uint64(ErrorCodeInvalidObjectStatus),
			Reason: "properties on object with non-normal status",
		}
	}
	return nil
}

// getOrCreateEntry returns the entry of trackAlias, creating a pending one if
// needed. Exceeding the pending track limit is a session error.
func (s *Session) getOrCreateEntry(trackAlias uint64) (*trackEntry, error) {
	s.tracksLock.Lock()
	defer s.tracksLock.Unlock()
	entry, ok := s.tracks[trackAlias]
	if ok {
		return entry, nil
	}
	if s.pendingTracks >= s.maxPendingTracks {
		return nil, &SessionError{
			Code:   uint64(ErrorCodeInternal),
			Reason: "too many unbound track aliases",
		}
	}
	entry = newTrackEntry()
	s.tracks[trackAlias] = entry
	s.pendingTracks++
	return entry, nil
}

// waitForReceiver blocks until trackAlias is bound to a receiver.
func (s *Session) waitForReceiver(trackAlias uint64) (objectReceiver, error) {
	entry, err := s.getOrCreateEntry(trackAlias)
	if err != nil {
		s.closeWithError(err)
		return nil, err
	}
	return entry.waitForReceiver(s.ctx)
}

func (s *Session) pushDatagramObject(trackAlias uint64, o *Object) {
	entry, err := s.getOrCreateEntry(trackAlias)
	if err != nil {
		s.closeWithError(err)
		return
	}
	if !entry.pushDatagram(o, s.maxPendingObjects) {
		s.logger.Info("pending object buffer overflow: dropping incoming object", "trackAlias", trackAlias)
	}
}

func (s *Session) bindTrackAlias(trackAlias uint64, r objectReceiver) error {
	s.tracksLock.Lock()
	defer s.tracksLock.Unlock()

	entry, pending := s.tracks[trackAlias]
	if !pending {
		entry = newTrackEntry()
		s.tracks[trackAlias] = entry
	}
	if err := entry.bind(r); err != nil {
		return err
	}
	if pending {
		s.pendingTracks--
	}
	return nil
}

// removeReceiver drops the track alias entry of r, if it has one.
func (s *Session) removeReceiver(r objectReceiver) {
	s.tracksLock.Lock()
	defer s.tracksLock.Unlock()

	for trackAlias, entry := range s.tracks {
		if entry.boundTo(r) {
			delete(s.tracks, trackAlias)
			return
		}
	}
}

func (s *Session) Subscribe(
	ctx context.Context,
	namespace [][]byte,
	name string,
	options ...OutgoingSubscribeRequestOption,
) (*OutgoingSubscribeRequest, error) {
	s.closeLock.Lock()
	if s.closeErr != nil {
		s.closeLock.Unlock()
		return nil, s.closeErr
	}
	s.closeLock.Unlock()

	requestID := s.requestIDs.next()
	stream, err := s.conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	s.logger.Debug("opened new stream for subscribe request", "requestID", requestID, "namespace", namespace, "name", name)
	rs, err := s.newRequestStream(stream)
	if err != nil {
		return nil, err
	}

	s.requestsLock.Lock()
	s.openRequests++
	s.requestsLock.Unlock()
	request, err := newOutgoingSubscribeRequest(requestID, s, rs, namespace, []byte(name), options...)
	if err != nil {
		s.requestEnded()
		rs.cancel(StreamResetErrorCodeCancelled)
		return nil, err
	}

	if err := s.goTracked(request.readMessages); err != nil {
		request.markClosed()
		rs.cancel(StreamResetErrorCodeCancelled)
		return nil, err
	}

	select {
	case err := <-request.response:
		if err != nil {
			return nil, err
		}
		return request, nil
	case <-ctx.Done():
		_ = request.Close()
		return nil, context.Cause(ctx)
	case <-s.ctx.Done():
		s.closeLock.Lock()
		defer s.closeLock.Unlock()
		return nil, s.closeErr
	}
}

// validateGoAwayURI checks the new session URI of a received GOAWAY. A
// non-nil result is the error the session must be closed with.
func (s *Session) validateGoAwayURI(uri string) *SessionError {
	if uri != "" && s.conn.Perspective() == quic.PerspectiveServer {
		return &SessionError{
			Code:   uint64(ErrorCodeRoleViolation),
			Reason: "GOAWAY with new session URI received by server",
		}
	}
	return nil
}

// onGoAway validates a GOAWAY received on the control stream and hands it to
// the handler. A non-nil result is the error the session must be closed with.
func (s *Session) onGoAway(msg *wire.GoAway) *SessionError {
	if err := s.validateGoAwayURI(msg.NewSessionURI); err != nil {
		return err
	}
	if s.handler != nil {
		s.handler.HandleGoAway(msg.NewSessionURI, millis(msg.Timeout))
	}
	return nil
}

// GoAway sends GOAWAY on the control stream to tell the peer that the session
// is going to be closed. Only servers may pass a non-empty uri, it names the
// session the peer should migrate to. timeout is announced to the peer as the
// time the session will stay open, truncated to milliseconds; zero means no
// specific timeout. After a nonzero timeout, the session is closed with
// GOAWAY_TIMEOUT if requests remain
// open. Requests arriving after GoAway are rejected with REQUEST_ERROR GOING_AWAY.
func (s *Session) GoAway(uri string, timeout time.Duration) error {
	if uri != "" && s.conn.Perspective() == quic.PerspectiveClient {
		return ErrGoAwayURIFromClient
	}
	if timeout < 0 {
		return fmt.Errorf("GOAWAY timeout must not be negative: %v", timeout)
	}
	s.closeLock.Lock()
	if s.closeErr != nil {
		s.closeLock.Unlock()
		return s.closeErr
	}
	s.closeLock.Unlock()

	s.requestsLock.Lock()
	if !s.goAwaySent.CompareAndSwap(false, true) {
		s.requestsLock.Unlock()
		return ErrGoAwaySent
	}
	s.requestsLock.Unlock()
	s.logger.Debug("sending GOAWAY", "uri", uri, "timeout", timeout)
	err := s.localControlStream.write(s.ctx, &wire.GoAway{
		NewSessionURI: uri,
		Timeout:       uint64(timeout.Milliseconds()),
	})
	if err != nil && !errors.Is(err, wire.ErrControlMessageTooLarge) {
		s.closeOnError(err)
	}
	if err != nil {
		return err
	}
	if ms := timeout.Milliseconds(); ms > 0 {
		deadline := time.Now().Add(time.Duration(ms) * time.Millisecond)
		return s.goTracked(func() {
			timer := time.NewTimer(time.Until(deadline))
			defer timer.Stop()
			select {
			case <-timer.C:
				s.requestsLock.Lock()
				defer s.requestsLock.Unlock()
				if s.openRequests > 0 {
					s.closeWithError(&SessionError{Code: uint64(ErrorCodeGoAwayTimeout), Reason: "GOAWAY timeout expired"})
				}
			case <-s.ctx.Done():
			}
		})
	}
	return nil
}

func (s *Session) requestEnded() {
	s.requestsLock.Lock()
	s.openRequests--
	s.requestsLock.Unlock()
}
