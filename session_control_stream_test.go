package moqtransport

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
)

func TestPeerSetupOptions(t *testing.T) {
	tests := []struct {
		name    string
		options []wire.KeyValuePair
		want    PeerSetupOptions
	}{
		{
			name: "defaults",
			want: PeerSetupOptions{MaxControlMessageSize: 65535},
		},
		{
			name: "advertised limits and repeated unknown options",
			options: []wire.KeyValuePair{
				{Type: wire.SetupOptionTypeMaxFilterRanges, Varint: 64},
				{Type: wire.SetupOptionTypeMaxRequestUpdates, Varint: 300},
				wire.MaxControlMessageSizeOption(131072),
				{Type: 0x1000, Varint: 1},
				{Type: 0x1000, Varint: 2},
				{Type: 0x1001, Bytes: []byte("a")},
				{Type: 0x1001, Bytes: []byte("b")},
			},
			want: PeerSetupOptions{MaxFilterRanges: 64, MaxRequestUpdates: 300, MaxControlMessageSize: 131072},
		},
		{
			name: "explicit zeros",
			options: []wire.KeyValuePair{
				{Type: wire.SetupOptionTypeMaxFilterRanges, Varint: 0},
				{Type: wire.SetupOptionTypeMaxRequestUpdates, Varint: 0},
			},
			want: PeerSetupOptions{MaxControlMessageSize: 65535},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			session, err := NewSession(conn, "")
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")

			before, ready := session.PeerSetupOptions()
			assert.False(t, ready)
			assert.Equal(t, PeerSetupOptions{MaxControlMessageSize: 65535}, before)

			setup := setupWithPath("/path")
			setup.Options = append(setup.Options, tt.options...)
			reader := conn.acceptUniStream(encodeControlMessage(t, setup))
			<-reader.drained
			got, ready := session.PeerSetupOptions()
			require.True(t, ready)
			assert.Equal(t, tt.want, got)
			assert.NoError(t, context.Cause(session.Context()))
		})
	}
}

func TestDuplicatePeerSetupLimitsCloseSession(t *testing.T) {
	for _, typ := range []uint64{
		wire.SetupOptionTypeMaxFilterRanges,
		wire.SetupOptionTypeMaxRequestUpdates,
		wire.SetupOptionTypeMaxControlMessageSize,
	} {
		t.Run(fmt.Sprintf("%x", typ), func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			session, err := NewSession(conn, "")
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")

			setup := setupWithPath("/path")
			setup.Options = append(setup.Options, wire.KeyValuePair{Type: typ}, wire.KeyValuePair{Type: typ})
			conn.acceptUniStream(encodeControlMessage(t, setup))
			select {
			case <-session.Context().Done():
				assert.ErrorIs(t, context.Cause(session.Context()), &SessionError{Code: uint64(ErrorCodeInvalidParameter)})
			case <-time.After(time.Second):
				t.Fatal("timeout waiting for session close")
			}
			_, ready := session.PeerSetupOptions()
			assert.False(t, ready)
		})
	}
}

func sessionCloseError(s *Session) error {
	s.closeLock.Lock()
	defer s.closeLock.Unlock()
	return s.closeErr
}

func acceptedControlStream(s *Session) *remoteControlStream {
	s.controlStreamLock.Lock()
	defer s.controlStreamLock.Unlock()
	return s.remoteControlStream
}

func TestDuplicateControlStreamClosesSession(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	setup := setupWithPath("/path")
	setup.Options = append(setup.Options, wire.MaxControlMessageSizeOption(131072))
	first := conn.acceptUniStream(encodeControlMessage(t, setup))
	<-first.drained
	accepted := acceptedControlStream(session)
	require.NotNil(t, accepted)

	setup = setupWithPath("/path")
	setup.Options = append(setup.Options, wire.MaxControlMessageSizeOption(262144))
	conn.acceptUniStream(encodeControlMessage(t, setup))
	require.Eventually(t, func() bool {
		return sessionCloseError(session) != nil
	}, time.Second, time.Millisecond)

	assert.ErrorIs(t, sessionCloseError(session), &SessionError{Code: uint64(ErrorCodeProtocolViolation)})
	assert.Same(t, accepted, acceptedControlStream(session))
	options, ready := session.PeerSetupOptions()
	assert.True(t, ready)
	assert.Equal(t, uint64(131072), options.MaxControlMessageSize)
	assert.Equal(t, uint64(131072), session.peerMaxControlMessageSize.Load())

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestRequestIDWrongParityClosesSession(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	// conn is PerspectiveServer, so the peer is a client and must use
	// even request IDs.
	conn.acceptStream(encodeControlMessage(t, &wire.Subscribe{
		RequestID:      1,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	}))

	require.Eventually(t, func() bool {
		return sessionCloseError(session) != nil
	}, time.Second, time.Millisecond)
	assert.ErrorIs(t, sessionCloseError(session), &SessionError{Code: uint64(ErrorCodeInvalidRequestID)})

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestDuplicateRequestIDClosesSession(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	requests := make(chan *IncomingSubscribeRequest, 1)
	handler.EXPECT().HandleSubscribe(gomock.Any()).Do(func(r *IncomingSubscribeRequest) {
		requests <- r
	})

	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	first := conn.acceptStream(encodeControlMessage(t, &wire.Subscribe{
		RequestID:      0,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	}))
	<-requests
	<-first.drained

	conn.acceptStream(encodeControlMessage(t, &wire.Subscribe{
		RequestID:      0,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
	}))

	require.Eventually(t, func() bool {
		return sessionCloseError(session) != nil
	}, time.Second, time.Millisecond)
	assert.ErrorIs(t, sessionCloseError(session), &SessionError{Code: uint64(ErrorCodeInvalidRequestID)})

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestControlStreamFINClosesSessionWithProtocolViolation(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	reader := conn.acceptUniStream(encodeControlMessage(t, setupWithPath("/path")))
	<-reader.drained
	require.NotNil(t, acceptedControlStream(session))

	reader.close(io.EOF)
	require.Eventually(t, func() bool {
		return sessionCloseError(session) != nil
	}, time.Second, time.Millisecond)

	assert.ErrorIs(t, sessionCloseError(session), &SessionError{Code: uint64(ErrorCodeProtocolViolation)})

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}
