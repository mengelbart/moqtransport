package moqtransport

import (
	"context"
	"math"
	"testing"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/mengelbart/moqtransport/varint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func filterParameter(t *testing.T, f LocationFilter) wire.Parameter {
	t.Helper()
	w, err := f.toWire()
	require.NoError(t, err)
	return wire.Parameter{Type: wire.ParameterTypeLocationFilter, Bytes: w.Append(nil)}
}

// acceptFiltered delivers a SUBSCRIBE carrying f and accepts it with state.
func acceptFiltered(t *testing.T, f LocationFilter, state PublicationState) (*IncomingSubscribeRequest, *Session) {
	t.Helper()
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	request, _ := acceptSubscribeMessage(t, conn, handler, subscribeMessage(filterParameter(t, f)))
	require.NoError(t, request.Accept(state))
	return request, session
}

func requireOutsideFilter(t *testing.T, request *IncomingSubscribeRequest, groupID uint64) {
	t.Helper()
	_, err := request.OpenSubgroup(groupID, 0, 0)
	assert.ErrorIs(t, err, ErrOutsideFilter, "group %d", groupID)
}

func requireObjectAllowed(t *testing.T, request *IncomingSubscribeRequest, groupID, objectID uint64, allowed bool) {
	t.Helper()
	subgroup, err := request.OpenSubgroup(groupID, 0, 0)
	require.NoError(t, err)
	_, err = subgroup.OpenObject(objectID, 0)
	if allowed {
		assert.NoError(t, err, "object %d/%d", groupID, objectID)
	} else {
		assert.ErrorIs(t, err, ErrOutsideFilter, "object %d/%d", groupID, objectID)
	}
	subgroup.Reset(StreamResetErrorCodeCancelled)
}

func TestSubscribeSendsFilter(t *testing.T) {
	for _, tc := range []struct {
		filter LocationFilter
		wire   []byte
	}{
		{LocationFilter{Type: FilterTypeNone}, []byte{0}},
		{NextGroupStartFilter(), []byte{1, 0}},
		{RelativeStartFilter(3), []byte{1, 3}},
		{LargestObjectFilter(), []byte{5}},
		{AbsoluteStartFilter(Location{Group: 2, Object: 3}), []byte{2, 2, 3}},
		{AbsoluteRangeFilter(Location{Group: 2, Object: 3}, 9), []byte{3, 2, 3, 7}},
		{AbsoluteObjectRangeFilter(Location{Group: 2, Object: 3}, Location{Group: 9, Object: 4}), []byte{4, 2, 3, 7, 4}},
	} {
		conn := newTestConnection(t)
		session, err := NewSession(conn, "")
		require.NoError(t, err)

		result, requestStream := subscribe(t, context.Background(), session, conn, WithLocationFilter(tc.filter))
		params := sentSubscribe(t, requestStream).Parameters
		data, ok := wire.BytesParameterValue(params, wire.ParameterTypeLocationFilter)
		require.True(t, ok)
		assert.Equal(t, tc.wire, data)
		w, err := wire.ParseLocationFilter(data)
		require.NoError(t, err)
		assert.Equal(t, tc.filter, filterFromWire(w))

		requestStream.feed(encodeControlMessage(t, &wire.SubscribeOk{TrackAlias: 1}))
		_, err = awaitSubscribe(t, result)
		require.NoError(t, err)

		session.CloseWithError(0, "closing")
		goleak.VerifyNone(t)
	}
}

func TestLocationFilterValidation(t *testing.T) {
	_, err := AbsoluteRangeFilter(Location{Group: 5}, 4).toWire()
	assert.ErrorIs(t, err, errInvalidFilter)
	_, err = LocationFilter{Type: 9}.toWire()
	assert.ErrorIs(t, err, errInvalidFilter)
	_, err = AbsoluteRangeFilter(Location{Group: 5}, 5).toWire()
	assert.NoError(t, err)
}

func TestIncomingSubscribeFilter(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	f := AbsoluteRangeFilter(Location{Group: 2, Object: 3}, 9)
	request, _ := acceptSubscribeMessage(t, conn, handler, subscribeMessage(filterParameter(t, f)))
	got, ok := request.LocationFilter()
	assert.True(t, ok)
	assert.Equal(t, f, got)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestIncomingSubscribeWithoutFilter(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	request, _ := acceptSubscribeMessage(t, conn, handler, subscribeMessage())
	_, ok := request.LocationFilter()
	assert.False(t, ok)
	require.NoError(t, request.Accept(NoObjects()))
	requireObjectAllowed(t, request, 0, 0, true)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestIncomingSubscribeInvalidFilterClosesSession(t *testing.T) {
	overflow := []byte{0x04}
	overflow = varint.Append(overflow, math.MaxUint64)
	overflow = append(overflow, 0x00, 0x01)

	for name, tc := range map[string]struct {
		data []byte
		code ErrorCode
	}{
		"unknown type": {[]byte{0x07}, ErrorCodeInvalidParameter},
		"overflow":     {overflow, ErrorCodeDeltaEncodingOverflow},
		"truncated":    {[]byte{0x03, 0x01}, ErrorCodeMalformedMessage},
	} {
		t.Run(name, func(t *testing.T) {
			conn := newTestConnection(t)
			handler := NewMockHandler(conn.ctrl)
			session, err := NewSession(conn, "", WithHandler(handler))
			require.NoError(t, err)

			conn.acceptStream(encodeControlMessage(t, subscribeMessage(wire.Parameter{
				Type:  wire.ParameterTypeLocationFilter,
				Bytes: tc.data,
			})))
			requireSessionError(t, session, tc.code)

			session.CloseWithError(0, "closing")
			goleak.VerifyNone(t)
		})
	}
}

func TestAbsoluteRangeFilterEnforced(t *testing.T) {
	request, session := acceptFiltered(t, AbsoluteRangeFilter(Location{Group: 5, Object: 3}, 7), NoObjects())

	requireOutsideFilter(t, request, 4)
	requireOutsideFilter(t, request, 8)
	requireObjectAllowed(t, request, 5, 2, false)
	requireObjectAllowed(t, request, 5, 3, true)
	requireObjectAllowed(t, request, 6, 0, true)
	requireObjectAllowed(t, request, 7, 100, true)

	assert.ErrorIs(t, request.SendDatagram(5, 2, 0, false, nil), ErrOutsideFilter)
	assert.ErrorIs(t, request.SendDatagram(8, 0, 0, false, nil), ErrOutsideFilter)
	assert.NoError(t, request.SendDatagram(5, 3, 0, false, nil))

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestAbsoluteStartFilterEnforced(t *testing.T) {
	request, session := acceptFiltered(t, AbsoluteStartFilter(Location{Group: 5, Object: 3}), NoObjects())

	requireOutsideFilter(t, request, 4)
	requireObjectAllowed(t, request, 5, 2, false)
	requireObjectAllowed(t, request, 5, 3, true)
	requireObjectAllowed(t, request, 1000, 0, true)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestLargestObjectFilterEnforced(t *testing.T) {
	request, session := acceptFiltered(t, LargestObjectFilter(), LargestObject(Location{Group: 10, Object: 4}))

	requireOutsideFilter(t, request, 9)
	requireObjectAllowed(t, request, 10, 4, false)
	requireObjectAllowed(t, request, 10, 5, true)
	requireObjectAllowed(t, request, 11, 0, true)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestNextGroupStartFilterEnforced(t *testing.T) {
	request, session := acceptFiltered(t, NextGroupStartFilter(), LargestObject(Location{Group: 10, Object: 4}))

	requireOutsideFilter(t, request, 10)
	requireObjectAllowed(t, request, 11, 0, true)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestRelativeFilterWithoutLargestObjectStartsAtZero(t *testing.T) {
	for _, f := range []LocationFilter{LargestObjectFilter(), NextGroupStartFilter(), RelativeStartFilter(5)} {
		request, session := acceptFiltered(t, f, NoObjects())
		requireObjectAllowed(t, request, 0, 0, true)
		session.CloseWithError(0, "closing")
		goleak.VerifyNone(t)
	}
}

func TestAcceptAllowsPublishedEndGroup(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	f := AbsoluteRangeFilter(Location{Group: 2}, 7)
	request, _ := acceptSubscribeMessage(t, conn, handler, subscribeMessage(filterParameter(t, f)))
	err = request.Accept(LargestObject(Location{Group: 8}))
	require.NoError(t, err)
	requireObjectAllowed(t, request, 7, 0, true)
	requireOutsideFilter(t, request, 8)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestAcceptWithEndGroupInProgress(t *testing.T) {
	request, session := acceptFiltered(t, AbsoluteRangeFilter(Location{Group: 2}, 7), LargestObject(Location{Group: 7, Object: 3}))
	requireObjectAllowed(t, request, 7, 4, true)
	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestRelativeStartClamps(t *testing.T) {
	for _, tc := range []struct {
		largest uint64
		back    uint64
		start   uint64
	}{
		{10, 0, 11}, {10, 1, 10}, {10, 12, 0},
		{math.MaxUint64, 0, math.MaxUint64},
		{math.MaxUint64, 1, math.MaxUint64},
		{math.MaxUint64, 2, math.MaxUint64 - 1},
	} {
		f := RelativeStartFilter(tc.back)
		got := resolveFilter(&f, &Location{Group: tc.largest})
		assert.Equal(t, tc.start, got.start.Group)
	}
	f := LargestObjectFilter()
	assert.True(t, resolveFilter(&f, &Location{Group: math.MaxUint64, Object: math.MaxUint64}).empty)
}

func TestAbsoluteObjectRangeFilterEnforced(t *testing.T) {
	request, session := acceptFiltered(t, AbsoluteObjectRangeFilter(Location{Group: 5, Object: 3}, Location{Group: 7, Object: 4}), NoObjects())
	requireObjectAllowed(t, request, 7, 4, true)
	requireObjectAllowed(t, request, 7, 5, false)
	assert.ErrorIs(t, request.SendDatagram(7, 5, 0, false, nil), ErrOutsideFilter)
	assert.NoError(t, request.SendDatagram(7, 4, 0, false, nil))
	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestExplicitNoLocationFilter(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	request, _ := acceptSubscribeMessage(t, conn, handler, subscribeMessage(filterParameter(t, LocationFilter{Type: FilterTypeNone})))
	_, ok := request.LocationFilter()
	assert.False(t, ok)
	require.NoError(t, request.Accept(LargestObject(Location{Group: 10, Object: 10})))
	requireObjectAllowed(t, request, 0, 0, true)
	assert.NoError(t, request.SendDatagram(100, 5, 0, false, nil))
	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestRelativeStartFilterEnforced(t *testing.T) {
	request, session := acceptFiltered(t, RelativeStartFilter(3), LargestObject(Location{Group: 10, Object: 4}))
	requireOutsideFilter(t, request, 7)
	requireObjectAllowed(t, request, 8, 0, true)
	assert.ErrorIs(t, request.SendDatagram(7, 0, 0, false, nil), ErrOutsideFilter)
	assert.NoError(t, request.SendDatagram(8, 0, 0, false, nil))
	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestEmptyAbsoluteObjectRange(t *testing.T) {
	f := AbsoluteObjectRangeFilter(Location{Group: 5, Object: 3}, Location{Group: 5, Object: 2})
	request, session := acceptFiltered(t, f, LargestObject(Location{Group: 6}))
	requireOutsideFilter(t, request, 5)
	assert.ErrorIs(t, request.SendDatagram(5, 3, 0, false, nil), ErrOutsideFilter)
	select {
	case <-request.Context().Done():
		t.Fatal("filter must not end the subscription")
	default:
	}
	require.NoError(t, request.Close(PublishDoneStatusCodeTrackEnded, ""))
	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestFilteredSubscriptionBeforeAccept(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	request, _ := acceptSubscribeMessage(t, conn, handler, subscribeMessage(filterParameter(t, NextGroupStartFilter())))
	assert.ErrorIs(t, request.SendDatagram(0, 0, 0, false, nil), errSubscriptionNotAccepted)
	_, err = request.OpenSubgroup(0, 0, 0)
	assert.ErrorIs(t, err, errSubscriptionNotAccepted)
	require.NoError(t, request.Accept(LargestObject(Location{Group: 1})))
	assert.ErrorIs(t, request.SendDatagram(1, 0, 0, false, nil), ErrOutsideFilter)
	assert.NoError(t, request.SendDatagram(2, 0, 0, false, nil))
	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestPausedAndLocationFilter(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	request, _ := acceptSubscribeMessage(t, conn, handler, subscribeMessage(
		wire.Parameter{Type: wire.ParameterTypePaused, Uint8: 1},
		filterParameter(t, AbsoluteStartFilter(Location{Group: 5})),
	))
	require.NoError(t, request.Accept(NoObjects()))
	for _, group := range []uint64{4, 5} {
		assert.ErrorIs(t, request.SendDatagram(group, 0, 0, false, nil), ErrSubscriptionPaused)
		_, err := request.OpenSubgroup(group, 0, 0)
		assert.ErrorIs(t, err, ErrSubscriptionPaused)
	}
	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}
