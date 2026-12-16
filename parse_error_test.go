package moqtransport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/mengelbart/moqtransport/varint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
)

func TestSessionParseErrorFetchObject(t *testing.T) {
	cases := map[error]ErrorCode{
		wire.ErrInvalidTrackNamespace: ErrorCodeInvalidTrackNamespace,
		wire.ErrEmptyTrackName:        ErrorCodeProtocolViolation,
		wire.ErrMalformedKeyValue:     ErrorCodeMalformedKeyValue,
		wire.ErrMalformedObject:       ErrorCodeMalformedObject,
		wire.ErrDeltaEncodingOverflow: ErrorCodeDeltaEncodingOverflow,
		wire.ErrUnexpectedMessage:     ErrorCodeUnexpectedMessage,
	}
	for err, code := range cases {
		se, ok := sessionParseError(fmt.Errorf("wrapped: %w", err))
		require.True(t, ok)
		assert.Equal(t, uint64(code), se.Code)
	}
}

func TestSessionControlReadErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		end  error
		code ErrorCode
	}{
		{"reset", nil, errTestStreamReset, ErrorCodeClosedControlStream},
		{"truncated message", []byte{0x40}, io.EOF, ErrorCodeMalformedMessage},
		{"unknown message", append(varint.Append(nil, 0x1fff), 0), nil, ErrorCodeUnexpectedMessage},
		{"wrong message on control stream", encodeControlMessage(t, &wire.SubscribeOk{}), nil, ErrorCodeUnexpectedMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			session, err := NewSession(conn, "")
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")
			reader := conn.acceptUniStream(encodeControlMessage(t, setupWithPath("/path")))
			reader.feed(tc.data)
			if tc.end != nil {
				reader.close(tc.end)
			}
			requireSessionError(t, session, tc.code)
		})
	}
}

func TestSessionRequestParseErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		end  error
		code ErrorCode
	}{
		{"unknown first message", append(varint.Append(nil, 0x1fff), 0), nil, ErrorCodeUnexpectedMessage},
		{"wrong first message", encodeControlMessage(t, &wire.SubscribeOk{}), nil, ErrorCodeUnexpectedMessage},
		{"truncated first message", []byte{0x40}, io.EOF, ErrorCodeMalformedMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			session, err := NewSession(conn, "")
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")
			reader := conn.acceptStream(tc.data)
			if tc.end != nil {
				reader.close(tc.end)
			}
			requireSessionError(t, session, tc.code)
		})
	}
}

func TestSessionEstablishedRequestReadErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		end  error
		code ErrorCode
	}{
		{"unknown", append(varint.Append(nil, 0x1fff), 0), nil, ErrorCodeUnexpectedMessage},
		{"truncated", []byte{0x40}, io.EOF, ErrorCodeMalformedMessage},
		{"unsolicited request error", encodeControlMessage(t, &wire.RequestError{}), nil, ErrorCodeUnexpectedMessage},
		{"unsolicited request ok", encodeControlMessage(t, &wire.RequestOk{}), nil, ErrorCodeUnexpectedMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			session, err := NewSession(conn, "")
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")
			_, reader := subscribeBoundWithStream(t, session, conn, 17)
			reader.feed(tc.data)
			if tc.end != nil {
				reader.close(tc.end)
			}
			requireSessionError(t, session, tc.code)
		})
	}
}

func TestDuplicateResponseAfterRequestError(t *testing.T) {
	defer goleak.VerifyNone(t)
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)
	defer session.CloseWithError(0, "closing")
	result, reader := subscribe(t, context.Background(), session, conn)
	reader.feed(encodeControlMessage(t, &wire.RequestError{ErrorCode: uint64(RequestErrorCodeDoesNotExist)}))
	_, err = awaitSubscribe(t, result)
	require.ErrorIs(t, err, &RequestError{Code: RequestErrorCodeDoesNotExist})
	reader.feed(encodeControlMessage(t, &wire.SubscribeOk{}))
	requireSessionError(t, session, ErrorCodeUnexpectedMessage)
}

func TestIncomingRequestReadErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		end  error
		code ErrorCode
	}{
		{"unknown", append(varint.Append(nil, 0x1fff), 0), nil, ErrorCodeUnexpectedMessage},
		{"truncated", []byte{0x40}, io.EOF, ErrorCodeMalformedMessage},
		{"wrong role", encodeControlMessage(t, &wire.PublishStateNotify{}), nil, ErrorCodeRoleViolation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			handler := NewMockHandler(conn.ctrl)
			requests := make(chan *IncomingSubscribeRequest, 1)
			handler.EXPECT().HandleSubscribe(gomock.Any()).Do(func(r *IncomingSubscribeRequest) { requests <- r })
			session, err := NewSession(conn, "", WithHandler(handler))
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")
			reader := conn.acceptStream(encodeControlMessage(t, &wire.Subscribe{
				TrackNamespace: [][]byte{[]byte("namespace")}, TrackName: []byte("track"),
			}))
			<-requests
			reader.feed(tc.data)
			if tc.end != nil {
				reader.close(tc.end)
			}
			requireSessionError(t, session, tc.code)
		})
	}
}

func TestSessionDataParseErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		send func(*testing.T, *testConnection, *Session)
		code ErrorCode
	}{
		{"truncated datagram", func(t *testing.T, c *testConnection, _ *Session) {
			c.sendDatagram([]byte{0})
		}, ErrorCodeMalformedObject},
		{"invalid datagram type preserved", func(t *testing.T, c *testConnection, _ *Session) {
			c.sendDatagram([]byte{0x10})
		}, ErrorCodeInvalidStreamHeader},
		{"truncated stream type", func(t *testing.T, c *testConnection, _ *Session) {
			c.acceptUniStream([]byte{0x80}).close(io.EOF)
		}, ErrorCodeInvalidStreamHeader},
		{"truncated stream header", func(t *testing.T, c *testConnection, _ *Session) {
			c.acceptUniStream([]byte{0x14}).close(io.EOF)
		}, ErrorCodeInvalidStreamHeader},
		{"truncated object", func(t *testing.T, c *testConnection, s *Session) {
			subscribeBound(t, s, c, 17)
			data := encodeDataStream(t, 17, 0, 0)
			c.acceptUniStream(append(data, 0)).close(io.EOF)
		}, ErrorCodeTruncatedObject},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			session, err := NewSession(conn, "")
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")
			tc.send(t, conn, session)
			requireSessionError(t, session, tc.code)
		})
	}
}

func TestIncomingRequestResetDoesNotCloseSession(t *testing.T) {
	defer goleak.VerifyNone(t)
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	requests := make(chan *IncomingSubscribeRequest, 1)
	handler.EXPECT().HandleSubscribe(gomock.Any()).Do(func(r *IncomingSubscribeRequest) { requests <- r })
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	defer session.CloseWithError(0, "closing")
	reader := conn.acceptStream(encodeControlMessage(t, &wire.Subscribe{
		TrackNamespace: [][]byte{[]byte("namespace")}, TrackName: []byte("track"),
	}))
	request := <-requests
	reader.close(errTestStreamReset)
	<-request.Context().Done()
	require.True(t, errors.Is(context.Cause(request.Context()), errTestStreamReset))
	requireSessionOpen(t, session)
}

func TestTruncatedObjectPayloadClosesSession(t *testing.T) {
	defer goleak.VerifyNone(t)
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)
	defer session.CloseWithError(0, "closing")
	request := subscribeBound(t, session, conn, 17)
	data := encodeDataStream(t, 17, 0, 0, testObject{0, "payload"})
	conn.acceptUniStream(data[:len(data)-1]).close(io.EOF)
	object := readObject(t, request)
	_, err = io.ReadAll(object.Payload)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.NoError(t, object.Close())
	requireSessionError(t, session, ErrorCodeTruncatedObject)
}
