package moqtransport

import (
	"testing"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestFullTrackNameKeyIsUnambiguous(t *testing.T) {
	assert.NotEqual(t,
		fullTrackNameKey([][]byte{[]byte("ab")}, []byte("c")),
		fullTrackNameKey([][]byte{[]byte("a")}, []byte("bc")),
	)
	assert.NotEqual(t,
		fullTrackNameKey([][]byte{[]byte("a"), []byte("b")}, nil),
		fullTrackNameKey([][]byte{[]byte("a")}, []byte("b")),
	)
}

func TestTrackAliasAllocator(t *testing.T) {
	a := newTrackAliasAllocator()
	ns := [][]byte{[]byte("ns")}

	first := a.alias(ns, []byte("a"))
	second := a.alias(ns, []byte("b"))
	assert.NotEqual(t, first, second)
	assert.Equal(t, first, a.alias(ns, []byte("a")))

	require.NoError(t, a.reserve(ns, []byte("c"), second+1))
	assert.Equal(t, second+1, a.alias(ns, []byte("c")))
	assert.ErrorIs(t, a.reserve(ns, []byte("d"), first), errTrackAliasInUse)
	assert.NoError(t, a.reserve(ns, []byte("a"), first))

	next := a.alias(ns, []byte("d"))
	assert.NotContains(t, []uint64{first, second, second + 1}, next)
}

func subscribeTo(requestID uint64, name string) *wire.Subscribe {
	return &wire.Subscribe{
		RequestID:      requestID,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte(name),
	}
}

func TestAcceptAllocatesTrackAliases(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	a, streamA := acceptSubscribeMessage(t, conn, handler, subscribeTo(0, "a"))
	require.NoError(t, a.Accept(NoObjects()))
	b, streamB := acceptSubscribeMessage(t, conn, handler, subscribeTo(2, "b"))
	require.NoError(t, b.Accept(NoObjects()))
	assert.NotEqual(t, a.TrackAlias(), b.TrackAlias())

	okA, ok := requestStreamMessage(t, streamA.written()).(*wire.SubscribeOk)
	require.True(t, ok)
	assert.Equal(t, a.TrackAlias(), okA.TrackAlias)
	okB, ok := requestStreamMessage(t, streamB.written()).(*wire.SubscribeOk)
	require.True(t, ok)
	assert.Equal(t, b.TrackAlias(), okB.TrackAlias)

	require.NoError(t, a.Close(PublishDoneStatusCodeTrackEnded, ""))
	again, _ := acceptSubscribeMessage(t, conn, handler, subscribeTo(4, "a"))
	require.NoError(t, again.Accept(NoObjects()))
	assert.Equal(t, a.TrackAlias(), again.TrackAlias())

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestAcceptWithTrackAliasInUseFails(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	a, _ := acceptSubscribeMessage(t, conn, handler, subscribeTo(0, "a"))
	require.NoError(t, a.Accept(NoObjects()))

	b, streamB := acceptSubscribeMessage(t, conn, handler, subscribeTo(2, "b"))
	assert.ErrorIs(t, b.Accept(NoObjects(), WithTrackAlias(a.TrackAlias())), errTrackAliasInUse)
	assert.Empty(t, streamB.written())

	require.NoError(t, b.Accept(NoObjects(), WithTrackAlias(a.TrackAlias()+10)))
	assert.Equal(t, a.TrackAlias()+10, b.TrackAlias())

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}
