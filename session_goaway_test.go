package moqtransport

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/mengelbart/moqtransport/quic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
)

type goAway struct {
	uri     string
	timeout time.Duration
}

// goAwayHandler records the GOAWAY messages passed to HandleGoAway.
func goAwayHandler(t *testing.T, conn *testConnection) (*MockHandler, <-chan goAway) {
	t.Helper()
	received := make(chan goAway, 1)
	handler := NewMockHandler(conn.ctrl)
	handler.EXPECT().HandleGoAway(gomock.Any(), gomock.Any()).Do(func(uri string, timeout time.Duration) {
		received <- goAway{uri, timeout}
	}).AnyTimes()
	return handler, received
}

func awaitGoAway(t *testing.T, received <-chan goAway) goAway {
	t.Helper()
	select {
	case g := <-received:
		return g
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for GOAWAY")
		return goAway{}
	}
}

func requireSessionOpen(t *testing.T, session *Session) {
	t.Helper()
	select {
	case <-session.Context().Done():
		t.Fatalf("session closed unexpectedly: %v", context.Cause(session.Context()))
	default:
	}
}

// controlStreamMessages decodes everything the session wrote on its control
// stream.
func controlStreamMessages(t *testing.T, conn *testConnection) []wire.ControlMessage {
	t.Helper()
	parser, err := wire.NewParser(bytes.NewReader(conn.controlStreamWritten()), 23, wire.StreamTypeControl)
	require.NoError(t, err)
	var msgs []wire.ControlMessage
	for {
		msg, err := parser.Read()
		if err != nil {
			return msgs
		}
		msgs = append(msgs, msg)
	}
}

func sentGoAway(t *testing.T, conn *testConnection) *wire.GoAway {
	t.Helper()
	msgs := controlStreamMessages(t, conn)
	require.Len(t, msgs, 2)
	_, ok := msgs[0].(*wire.Setup)
	require.True(t, ok, "expected *wire.Setup first, got %T", msgs[0])
	msg, ok := msgs[1].(*wire.GoAway)
	require.True(t, ok, "expected *wire.GoAway, got %T", msgs[1])
	return msg
}

// requestStreamMessage decodes the single message written on a request stream.
func requestStreamMessage(t *testing.T, data []byte) wire.ControlMessage {
	t.Helper()
	parser, err := wire.NewParser(bytes.NewReader(data), 23, wire.StreamTypeRequest)
	require.NoError(t, err)
	msg, err := parser.Read()
	require.NoError(t, err)
	return msg
}

func TestGoAwayReceived(t *testing.T) {
	conn := newTestConnection(t)
	handler, received := goAwayHandler(t, conn)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	reader := conn.acceptUniStream(encodeControlMessage(t, setupWithPath("/path")))
	reader.feed(encodeControlMessage(t, &wire.GoAway{Timeout: 1500}))

	assert.Equal(t, goAway{"", 1500 * time.Millisecond}, awaitGoAway(t, received))
	requireSessionOpen(t, session)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestGoAwayWithURIReceivedByClient(t *testing.T) {
	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	handler, received := goAwayHandler(t, conn)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	reader := conn.acceptUniStream(encodeControlMessage(t, setupWithPath("/path")))
	reader.feed(encodeControlMessage(t, &wire.GoAway{NewSessionURI: "moqt://new"}))

	assert.Equal(t, goAway{"moqt://new", 0}, awaitGoAway(t, received))
	requireSessionOpen(t, session)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestGoAwayWithURIReceivedByServerClosesSession(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	reader := conn.acceptUniStream(encodeControlMessage(t, setupWithPath("/path")))
	reader.feed(encodeControlMessage(t, &wire.GoAway{NewSessionURI: "moqt://new"}))

	requireSessionError(t, session, ErrorCodeRoleViolation)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestDuplicateGoAwayClosesSession(t *testing.T) {
	conn := newTestConnection(t)
	handler, received := goAwayHandler(t, conn)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	reader := conn.acceptUniStream(encodeControlMessage(t, setupWithPath("/path")))
	reader.feed(encodeControlMessage(t, &wire.GoAway{}))
	awaitGoAway(t, received)
	requireSessionOpen(t, session)

	reader.feed(encodeControlMessage(t, &wire.GoAway{}))
	requireSessionError(t, session, ErrorCodeUnexpectedMessage)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestGoAwayURITooLongClosesSession(t *testing.T) {
	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	reader := conn.acceptUniStream(encodeControlMessage(t, setupWithPath("/path")))
	reader.feed(encodeControlMessage(t, &wire.GoAway{
		NewSessionURI: strings.Repeat("a", 8193),
	}))

	requireSessionError(t, session, ErrorCodeFieldLengthExceeded)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestGoAwaySend(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	require.NoError(t, session.GoAway("moqt://new", 2*time.Second))

	msg := sentGoAway(t, conn)
	assert.Equal(t, "moqt://new", msg.NewSessionURI)
	assert.Equal(t, uint64(2000), msg.Timeout)

	assert.ErrorIs(t, session.GoAway("", 0), ErrGoAwaySent)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestGoAwaySendAfterPeerRequest(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	requests := make(chan *IncomingSubscribeRequest, 1)
	handler.EXPECT().HandleSubscribe(gomock.Any()).Do(func(r *IncomingSubscribeRequest) {
		requests <- r
	})
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	conn.acceptStream(encodeControlMessage(t, &wire.Subscribe{
		RequestID:      4,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	}))
	<-requests

	require.NoError(t, session.GoAway("", 0))
	assert.Equal(t, uint64(0), sentGoAway(t, conn).Timeout)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestGoAwayWithURIFromClientFails(t *testing.T) {
	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	assert.ErrorIs(t, session.GoAway("moqt://new", 0), ErrGoAwayURIFromClient)
	require.Eventually(t, func() bool {
		return len(controlStreamMessages(t, conn)) == 1
	}, time.Second, time.Millisecond)
	_, ok := controlStreamMessages(t, conn)[0].(*wire.Setup)
	assert.True(t, ok)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestGoAwayAfterCloseFails(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	session.CloseWithError(0, "closing")
	assert.ErrorIs(t, session.GoAway("", 0), &SessionError{Code: 0})
	goleak.VerifyNone(t)
}

func TestGoAwayWhileSetupBlockedReturnsOnClose(t *testing.T) {
	conn := newTestConnection(t)
	conn.sendStreamWriteBlock = make(chan struct{})
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	result := make(chan error, 1)
	go func() { result <- session.GoAway("", 0) }()

	session.closeWithError(&SessionError{Code: 0, Reason: "closing"})
	select {
	case err := <-result:
		assert.ErrorIs(t, err, &SessionError{Code: 0})
	case <-time.After(time.Second):
		t.Fatal("GoAway did not return after the session was closed")
	}

	close(conn.sendStreamWriteBlock)
	session.CloseWithError(0, "closing")
	assert.Len(t, controlStreamMessages(t, conn), 1)
	goleak.VerifyNone(t)
}

func TestRequestAfterGoAwayRejected(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	require.NoError(t, session.GoAway("", 0))

	_, stream := conn.acceptStreamCapturing(encodeControlMessage(t, &wire.Subscribe{
		RequestID:      0,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	}))
	<-stream.closed

	reqErr, ok := requestStreamMessage(t, stream.written()).(*wire.RequestError)
	require.True(t, ok, "expected *wire.RequestError")
	assert.Equal(t, uint64(RequestErrorCodeGoingAway), reqErr.ErrorCode)
	requireSessionOpen(t, session)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestDuplicateRequestIDAfterGoAwayClosesSession(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	require.NoError(t, session.GoAway("", 0))

	subscribe := encodeControlMessage(t, &wire.Subscribe{
		RequestID:      0,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	})
	_, first := conn.acceptStreamCapturing(subscribe)
	<-first.closed
	conn.acceptStream(subscribe)

	require.Eventually(t, func() bool {
		return sessionCloseError(session) != nil
	}, time.Second, time.Millisecond)
	assert.ErrorIs(t, sessionCloseError(session), &SessionError{Code: uint64(ErrorCodeInvalidRequestID)})

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestRequestGoAwayReceived(t *testing.T) {
	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	received := make(chan goAway, 1)
	result, requestStream := subscribe(t, context.Background(), session, conn, WithGoAwayHandler(func(uri string, timeout time.Duration) {
		received <- goAway{uri, timeout}
	}))
	requestStream.feed(encodeControlMessage(t, &wire.SubscribeOk{TrackAlias: 1}))
	request, err := awaitSubscribe(t, result)
	require.NoError(t, err)

	requestStream.feed(encodeControlMessage(t, &wire.GoAway{NewSessionURI: "moqt://new", Timeout: 500}))
	assert.Equal(t, goAway{"moqt://new", 500 * time.Millisecond}, awaitGoAway(t, received))

	// The subscription is unaffected.
	conn.sendDatagram(encodeDatagram(1, 0, 0, "payload"))
	obj, err := request.ReadObject(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "payload", string(readPayload(t, obj)))
	requireSessionOpen(t, session)

	requestStream.feed(encodeControlMessage(t, &wire.GoAway{}))
	requireSessionError(t, session, ErrorCodeUnexpectedMessage)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestRequestGoAwayBeforeResponseWithoutHandler(t *testing.T) {
	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	result, requestStream := subscribe(t, context.Background(), session, conn)
	requestStream.feed(encodeControlMessage(t, &wire.GoAway{}))
	requestStream.feed(encodeControlMessage(t, &wire.SubscribeOk{TrackAlias: 1}))
	_, err = awaitSubscribe(t, result)
	require.NoError(t, err)
	requireSessionOpen(t, session)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestRequestGoAwayWithURIReceivedByServerClosesSession(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	_, requestStream := subscribe(t, context.Background(), session, conn)
	requestStream.feed(encodeControlMessage(t, &wire.GoAway{NewSessionURI: "moqt://new"}))
	requireSessionError(t, session, ErrorCodeRoleViolation)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestIncomingRequestGoAwaySend(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	requests := make(chan *IncomingSubscribeRequest, 1)
	handler.EXPECT().HandleSubscribe(gomock.Any()).Do(func(r *IncomingSubscribeRequest) {
		requests <- r
	})
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	_, stream := conn.acceptStreamCapturing(encodeControlMessage(t, &wire.Subscribe{
		RequestID:      0,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	}))
	request := <-requests

	require.NoError(t, request.GoAway("moqt://new", time.Second))
	msg, ok := requestStreamMessage(t, stream.written()).(*wire.GoAway)
	require.True(t, ok, "expected *wire.GoAway")
	assert.Equal(t, "moqt://new", msg.NewSessionURI)
	assert.Equal(t, uint64(1000), msg.Timeout)

	assert.ErrorIs(t, request.GoAway("", 0), ErrGoAwaySent)

	request.Reject(RequestErrorCodeGoingAway, "gone")
	assert.ErrorIs(t, request.GoAway("", 0), errSubscriptionClosed)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestIncomingRequestGoAwayWithURIFromClientFails(t *testing.T) {
	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	handler := NewMockHandler(conn.ctrl)
	requests := make(chan *IncomingSubscribeRequest, 1)
	handler.EXPECT().HandleSubscribe(gomock.Any()).Do(func(r *IncomingSubscribeRequest) {
		requests <- r
	})
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	_, stream := conn.acceptStreamCapturing(encodeControlMessage(t, &wire.Subscribe{
		RequestID:      1,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	}))
	request := <-requests

	assert.ErrorIs(t, request.GoAway("moqt://new", 0), ErrGoAwayURIFromClient)
	assert.Empty(t, stream.written())

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestIncomingRequestGoAwayWithoutHandler(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	requests := make(chan *IncomingSubscribeRequest, 1)
	handler.EXPECT().HandleSubscribe(gomock.Any()).Do(func(r *IncomingSubscribeRequest) {
		requests <- r
	})
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	reader := conn.acceptStream(encodeControlMessage(t, &wire.Subscribe{
		RequestID:      0,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	}))
	<-requests

	reader.feed(encodeControlMessage(t, &wire.GoAway{Timeout: 10}))
	requireProtocolViolation(t, session)
	var sessErr *SessionError
	require.ErrorAs(t, sessionCloseError(session), &sessErr)
	assert.Equal(t, "GOAWAY received by request receiver", sessErr.Reason)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestIncomingRequestGoAwayWithURIIsProtocolViolation(t *testing.T) {
	defer goleak.VerifyNone(t)
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	handler.EXPECT().HandleSubscribe(gomock.Any())
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	defer session.CloseWithError(0, "closing")
	reader := conn.acceptStream(encodeControlMessage(t, &wire.Subscribe{
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	}))
	reader.feed(encodeControlMessage(t, &wire.GoAway{NewSessionURI: "moqt://new"}))
	requireProtocolViolation(t, session)
}

func TestGoAwayTimeoutWithOpenRequests(t *testing.T) {
	for _, outgoing := range []bool{false, true} {
		name := "incoming"
		if outgoing {
			name = "outgoing"
		}
		t.Run(name, func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			handler := NewMockHandler(conn.ctrl)
			session, err := NewSession(conn, "", WithHandler(handler))
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")

			if outgoing {
				subscribeBound(t, session, conn, 1)
			} else {
				acceptSubscribe(t, conn, handler)
			}
			require.NoError(t, session.GoAway("", 30*time.Millisecond))
			requireSessionError(t, session, ErrorCodeGoAwayTimeout)
		})
	}
}

func TestGoAwayTimeoutAfterRequestEnds(t *testing.T) {
	for _, outgoing := range []bool{false, true} {
		name := "incoming"
		if outgoing {
			name = "outgoing"
		}
		t.Run(name, func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			handler := NewMockHandler(conn.ctrl)
			session, err := NewSession(conn, "", WithHandler(handler))
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")

			if outgoing {
				request := subscribeBound(t, session, conn, 1)
				require.NoError(t, session.GoAway("", 30*time.Millisecond))
				require.NoError(t, request.Close())
			} else {
				request, _ := acceptSubscribe(t, conn, handler)
				require.NoError(t, session.GoAway("", 30*time.Millisecond))
				request.Reject(RequestErrorCodeGoingAway, "gone")
			}
			time.Sleep(60 * time.Millisecond)
			requireSessionOpen(t, session)
		})
	}
}

func TestIncomingRequestGoAwayTimeout(t *testing.T) {
	defer goleak.VerifyNone(t)
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	defer session.CloseWithError(0, "closing")

	request, _ := acceptSubscribe(t, conn, handler)
	require.NoError(t, request.Accept(NoObjects()))
	_, err = request.OpenSubgroup(0, 0, 0)
	require.NoError(t, err)
	require.NoError(t, request.GoAway("", 30*time.Millisecond))
	requireContextDone(t, request.Context())
	assert.Equal(t, []uint32{uint32(StreamResetErrorCodeGoingAway)}, conn.bidiStreamResets())
	assert.Equal(t, []uint32{uint32(StreamResetErrorCodeGoingAway)}, conn.uniStreamResets())
	assert.ErrorIs(t, request.Close(PublishDoneStatusCodeGoingAway, ""), errSubscriptionClosed)
	requireSessionOpen(t, session)
}

func TestIncomingRequestGoAwayTimeoutCancelled(t *testing.T) {
	defer goleak.VerifyNone(t)
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	defer session.CloseWithError(0, "closing")

	request, _ := acceptSubscribe(t, conn, handler)
	require.NoError(t, request.GoAway("", 30*time.Millisecond))
	request.Reject(RequestErrorCodeGoingAway, "gone")
	time.Sleep(60 * time.Millisecond)
	assert.Empty(t, conn.bidiStreamResets())
	requireSessionOpen(t, session)
}

func TestGoAwayZeroAndNegativeTimeout(t *testing.T) {
	defer goleak.VerifyNone(t)
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	defer session.CloseWithError(0, "closing")

	request, _ := acceptSubscribe(t, conn, handler)
	require.Error(t, request.GoAway("", -time.Millisecond))
	require.Error(t, session.GoAway("", -time.Millisecond))
	require.NoError(t, request.GoAway("", 0))
	require.NoError(t, session.GoAway("", 0))
	time.Sleep(60 * time.Millisecond)
	requireSessionOpen(t, session)
	assert.NoError(t, request.Context().Err())
	assert.Empty(t, conn.bidiStreamResets())
}

func TestRequestGoAwayThenStreamFIN(t *testing.T) {
	defer goleak.VerifyNone(t)
	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	session, err := NewSession(conn, "")
	require.NoError(t, err)
	defer session.CloseWithError(0, "closing")

	received := make(chan goAway, 1)
	result, stream := subscribe(t, context.Background(), session, conn, WithGoAwayHandler(func(uri string, timeout time.Duration) {
		received <- goAway{uri, timeout}
	}))
	stream.feed(encodeControlMessage(t, &wire.SubscribeOk{TrackAlias: 1}))
	request, err := awaitSubscribe(t, result)
	require.NoError(t, err)
	stream.feed(encodeControlMessage(t, &wire.GoAway{}))
	awaitGoAway(t, received)
	stream.close(io.EOF)
	_, err = request.ReadObject(context.Background())
	require.ErrorIs(t, err, ErrRequestClosed)
	assert.False(t, hasTrackAlias(session, 1))
	requireSessionOpen(t, session)
}
