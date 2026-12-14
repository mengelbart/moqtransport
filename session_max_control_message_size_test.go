package moqtransport

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/mengelbart/moqtransport/quic"
	"github.com/mengelbart/moqtransport/varint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestWithMaxControlMessageSizeValidation(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	_, err := NewSession(conn, "", WithMaxControlMessageSize(65534))
	assert.Error(t, err)
}

func TestSessionAdvertisesMaxControlMessageSize(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	session, err := NewSession(conn, "/path", WithMaxControlMessageSize(131072))
	require.NoError(t, err)
	defer session.CloseWithError(uint64(ErrorCodeNoError), "done")

	require.Eventually(t, func() bool {
		return len(controlStreamMessages(t, conn)) == 1
	}, time.Second, time.Millisecond)

	setup, ok := controlStreamMessages(t, conn)[0].(*wire.Setup)
	require.True(t, ok)
	got, err := wire.ParseMaxControlMessageSize(setup.Options)
	require.NoError(t, err)
	assert.Equal(t, uint64(131072), got)
}

func TestSessionRejectsOversizedControlMessage(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)
	defer session.CloseWithError(uint64(ErrorCodeNoError), "done")

	// Send SETUP with body length > default 65535.
	var buf bytes.Buffer
	buf.Write(varint.Append(nil, uint64(wire.ControlMessageTypeSetup)))
	buf.Write(varint.Append(nil, 65536))
	conn.acceptUniStream(buf.Bytes())

	select {
	case <-session.Context().Done():
		var se *SessionError
		require.ErrorAs(t, context.Cause(session.Context()), &se)
		assert.Equal(t, uint64(ErrorCodeFieldLengthExceeded), se.Code)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for session close")
	}
}

func TestSessionRejectsOversizedRequestMessage(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)
	defer session.CloseWithError(uint64(ErrorCodeNoError), "done")

	conn.acceptUniStream(encodeControlMessage(t, setupWithPath("/path")))

	var buf bytes.Buffer
	buf.Write(varint.Append(nil, uint64(wire.ControlMessageTypeSubscribe)))
	buf.Write(varint.Append(nil, 65536))
	conn.acceptStream(buf.Bytes())

	select {
	case <-session.Context().Done():
		var se *SessionError
		require.ErrorAs(t, context.Cause(session.Context()), &se)
		assert.Equal(t, uint64(ErrorCodeFieldLengthExceeded), se.Code)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for session close")
	}
}

func TestSessionRejectsOversizedReasonPhrase(t *testing.T) {
	for _, tc := range []struct {
		name string
		typ  wire.ControlMessageType
	}{
		{"RequestError", wire.ControlMessageTypeRequestError},
		{"PublishDone", wire.ControlMessageTypePublishDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer goleak.VerifyNone(t)
			conn := newTestConnection(t)
			session, err := NewSession(conn, "")
			require.NoError(t, err)
			defer session.CloseWithError(0, "closing")

			_, stream := subscribe(t, context.Background(), session, conn)
			// Both messages start with two varints followed by a reason phrase.
			body := []byte{0, 0}
			body = varint.Append(body, 1025)
			body = append(body, bytes.Repeat([]byte("x"), 1025)...)
			raw := varint.Append(nil, uint64(tc.typ))
			raw = varint.Append(raw, uint64(len(body)))
			stream.feed(append(raw, body...))

			select {
			case <-session.Context().Done():
				var se *SessionError
				require.ErrorAs(t, context.Cause(session.Context()), &se)
				assert.Equal(t, uint64(ErrorCodeFieldLengthExceeded), se.Code)
			case <-time.After(time.Second):
				t.Fatal("timeout waiting for session close")
			}
		})
	}
}

func TestSessionRejectsMalformedMessageLength(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)
	defer session.CloseWithError(uint64(ErrorCodeNoError), "done")

	conn.acceptUniStream(encodeControlMessage(t, setupWithPath("/path")))

	// Encode a GOAWAY with declared length larger than body + 1 trailing byte.
	raw := encodeControlMessage(t, &wire.GoAway{NewSessionURI: "", Timeout: 5})
	_, typeLen, err := varint.Parse(raw)
	require.NoError(t, err)
	origLen, lenLen, err := varint.Parse(raw[typeLen:])
	require.NoError(t, err)
	body := raw[typeLen+lenLen:]

	var malformed bytes.Buffer
	malformed.Write(raw[:typeLen])
	malformed.Write(varint.Append(nil, origLen+1))
	malformed.Write(body)
	malformed.WriteByte(0xff)

	conn.acceptStream(malformed.Bytes())

	select {
	case <-session.Context().Done():
		var se *SessionError
		require.ErrorAs(t, context.Cause(session.Context()), &se)
		assert.Equal(t, uint64(ErrorCodeMalformedMessage), se.Code)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for session close")
	}
}

func TestSessionRejectsInvalidMaxControlMessageSizeInSetup(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)
	defer session.CloseWithError(uint64(ErrorCodeNoError), "done")

	conn.acceptUniStream(encodeControlMessage(t, &wire.Setup{
		Options: []wire.KeyValuePair{
			{Type: wire.SetupOptionTypePath, Bytes: []byte("/path")},
			wire.MaxControlMessageSizeOption(65534),
		},
	}))

	select {
	case <-session.Context().Done():
		var se *SessionError
		require.ErrorAs(t, context.Cause(session.Context()), &se)
		assert.Equal(t, uint64(ErrorCodeInvalidParameter), se.Code)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for session close")
	}
}

func TestSessionRejectsMalformedMaxControlMessageSizeInSetup(t *testing.T) {
	defer goleak.VerifyNone(t)
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)
	defer session.CloseWithError(0, "closing")

	setup := setupWithPath("/path")
	setup.Options = append(setup.Options, wire.KeyValuePair{
		Type:  wire.SetupOptionTypeMaxControlMessageSize,
		Bytes: []byte{0xff},
	})
	conn.acceptUniStream(encodeControlMessage(t, setup))
	requireSessionError(t, session, ErrorCodeMalformedKeyValue)
}

func TestSessionSenderEnforcesPeerMaxControlMessageSize(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnectionWithPerspective(t, quic.PerspectiveClient)
	session, err := NewSession(conn, "/path")
	require.NoError(t, err)
	defer session.CloseWithError(uint64(ErrorCodeNoError), "done")

	largeName := strings.Repeat("x", 70000)

	// Before peer SETUP arrives, default limit (65535) rejects >65535 byte messages.
	_, err = session.Subscribe(context.Background(), [][]byte{[]byte("ns")}, largeName)
	require.Error(t, err)
	assert.ErrorIs(t, err, wire.ErrControlMessageTooLarge)

	// Deliver peer SETUP advertising 131072.
	conn.acceptUniStream(encodeControlMessage(t, &wire.Setup{
		Options: []wire.KeyValuePair{
			{Type: wire.SetupOptionTypePath, Bytes: []byte("/path")},
			wire.MaxControlMessageSizeOption(131072),
		},
	}))
	require.Eventually(t, func() bool {
		return session.peerMaxControlMessageSize.Load() == 131072
	}, time.Second, time.Millisecond)

	// Now sending the 70000-byte Subscribe succeeds on the wire.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = session.Subscribe(ctx, [][]byte{[]byte("ns")}, largeName)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}
