package moqtransport

import (
	"context"
	"testing"
	"time"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
)

// sentSubscribe returns the SUBSCRIBE written on a request stream opened by
// the session.
func sentSubscribe(t *testing.T, requestStream *blockingReader) *wire.Subscribe {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(requestStream.writes.written()) > 0
	}, time.Second, time.Millisecond)
	msg, ok := requestStreamMessage(t, requestStream.writes.written()).(*wire.Subscribe)
	require.True(t, ok)
	return msg
}

// acceptSubscribeMessage delivers msg on a new bidirectional stream and returns
// the request handed to the handler.
func acceptSubscribeMessage(t *testing.T, conn *testConnection, handler *MockHandler, msg *wire.Subscribe) (*IncomingSubscribeRequest, *capturingStream) {
	t.Helper()
	requests := make(chan *IncomingSubscribeRequest, 1)
	handler.EXPECT().HandleSubscribe(gomock.Any()).Do(func(r *IncomingSubscribeRequest) {
		requests <- r
	})
	_, stream := conn.acceptStreamCapturing(encodeControlMessage(t, msg))
	select {
	case r := <-requests:
		return r, stream
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for HandleSubscribe")
		return nil, nil
	}
}

func subscribeMessage(params ...wire.Parameter) *wire.Subscribe {
	return &wire.Subscribe{
		RequestID:      0,
		TrackNamespace: [][]byte{[]byte("namespace")},
		TrackName:      []byte("track"),
		Parameters:     params,
	}
}

func TestSubscribeWithoutOptionsSendsNoParameters(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	result, requestStream := subscribe(t, context.Background(), session, conn)
	assert.Empty(t, sentSubscribe(t, requestStream).Parameters)
	requestStream.feed(encodeControlMessage(t, &wire.SubscribeOk{TrackAlias: 1}))
	_, err = awaitSubscribe(t, result)
	require.NoError(t, err)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestSubscribeSendsParameters(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	result, requestStream := subscribe(t, context.Background(), session, conn,
		WithSubscriberPriority(7),
		WithGroupOrder(GroupOrderDescending),
		WithPaused(true),
		WithSubgroupDeliveryTimeout(2*time.Second),
		WithObjectDeliveryTimeout(300*time.Millisecond),
		WithRendezvousTimeout(time.Second),
		WithNewGroupRequest(0),
		WithSubscriberPriority(9),
		WithIncludeProperties(false),
	)
	params := sentSubscribe(t, requestStream).Parameters
	require.NoError(t, wire.ValidateParameters(wire.ScopeSubscribe, params))
	assert.ElementsMatch(t, []wire.Parameter{
		{Type: wire.ParameterTypeObjectDeliveryTimeout, Varint: 300},
		{Type: wire.ParameterTypeRendezvousTimeout, Varint: 1000},
		{Type: wire.ParameterTypeSubgroupDeliveryTimeout, Varint: 2000},
		{Type: wire.ParameterTypePaused, Uint8: 1},
		{Type: wire.ParameterTypeSubscriberPriority, Uint8: 9},
		{Type: wire.ParameterTypeGroupOrder, Uint8: 2},
		{Type: wire.ParameterTypeNewGroupRequest, Varint: 0},
		{Type: wire.ParameterTypeIncludeProperties, Uint8: 0},
	}, params)

	requestStream.feed(encodeControlMessage(t, &wire.SubscribeOk{TrackAlias: 1}))
	_, err = awaitSubscribe(t, result)
	require.NoError(t, err)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestWithPausedOverridesPreviousValue(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options []OutgoingSubscribeRequestOption
		want    uint8
	}{
		{"explicitly unpaused", []OutgoingSubscribeRequestOption{WithPaused(false)}, 0},
		{"unpause", []OutgoingSubscribeRequestOption{WithPaused(true), WithPaused(false)}, 0},
		{"pause", []OutgoingSubscribeRequestOption{WithPaused(false), WithPaused(true)}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := newTestConnection(t)
			session, err := NewSession(conn, "")
			require.NoError(t, err)

			result, stream := subscribe(t, context.Background(), session, conn, tc.options...)
			assert.Equal(t, []wire.Parameter{{Type: wire.ParameterTypePaused, Uint8: tc.want}}, sentSubscribe(t, stream).Parameters)
			stream.feed(encodeControlMessage(t, &wire.SubscribeOk{TrackAlias: 1}))
			_, err = awaitSubscribe(t, result)
			require.NoError(t, err)

			session.CloseWithError(0, "closing")
			goleak.VerifyNone(t)
		})
	}
}

func TestSubscribeOptionErrors(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	for _, opt := range []OutgoingSubscribeRequestOption{
		WithGroupOrder(GroupOrderPublisher),
		WithGroupOrder(3),
		WithSubgroupDeliveryTimeout(-time.Second),
	} {
		_, err := session.Subscribe(context.Background(), [][]byte{[]byte("namespace")}, "track", opt)
		assert.Error(t, err)
	}

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestSubscribeOkParameters(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	result, requestStream := subscribe(t, context.Background(), session, conn)
	requestStream.feed(encodeControlMessage(t, &wire.SubscribeOk{
		TrackAlias: 1,
		Parameters: []wire.Parameter{
			{Type: wire.ParameterTypeExpires, Varint: 5000},
			{Type: wire.ParameterTypeLargestObject, Location: wire.Location{Group: 3, Object: 4}},
		},
		Properties: []wire.KeyValuePair{
			{Type: 2, Varint: 10},
			{Type: 3, Bytes: []byte("value")},
		},
	}))
	request, err := awaitSubscribe(t, result)
	require.NoError(t, err)

	assert.Equal(t, 5*time.Second, request.Expires())
	largest, ok := request.LargestObject()
	assert.True(t, ok)
	assert.Equal(t, Location{Group: 3, Object: 4}, largest)
	assert.Equal(t, []Property{
		{Type: 2, Value: 10},
		{Type: 3, Bytes: []byte("value")},
	}, request.TrackProperties())

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestSubscribeOkWithoutParameters(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	request := subscribeBound(t, session, conn, 1)
	assert.Zero(t, request.Expires())
	_, ok := request.LargestObject()
	assert.False(t, ok)
	assert.Empty(t, request.TrackProperties())

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestSubscribeOkInvalidParameterClosesSession(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	result, requestStream := subscribe(t, context.Background(), session, conn)
	requestStream.feed(encodeControlMessage(t, &wire.SubscribeOk{
		TrackAlias: 1,
		Parameters: []wire.Parameter{{Type: wire.ParameterTypePaused, Uint8: 1}},
	}))
	_, err = awaitSubscribe(t, result)
	assert.Error(t, err)
	requireSessionError(t, session, ErrorCodeInvalidParameter)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestSubscribeOkUnknownParameterClosesSession(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)

	result, requestStream := subscribe(t, context.Background(), session, conn)
	requestStream.feed(encodeControlMessage(t, &wire.SubscribeOk{
		TrackAlias: 1,
		Parameters: []wire.Parameter{{Type: 0x3e}},
	}))
	_, err = awaitSubscribe(t, result)
	assert.Error(t, err)
	requireSessionError(t, session, ErrorCodeInvalidParameter)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestPublishStateNotifyInvalidParametersCloseSession(t *testing.T) {
	conn := newTestConnection(t)
	session, err := NewSession(conn, "")
	require.NoError(t, err)
	result, stream := subscribe(t, context.Background(), session, conn)
	stream.feed(encodeControlMessage(t, &wire.SubscribeOk{TrackAlias: 1}))
	_, err = awaitSubscribe(t, result)
	require.NoError(t, err)
	stream.feed(encodeControlMessage(t, &wire.PublishStateNotify{
		Parameters: []wire.Parameter{{Type: wire.ParameterTypeIncludeProperties, Uint8: 1}},
	}))
	requireSessionError(t, session, ErrorCodeInvalidParameter)
	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestParameterParseErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code ErrorCode
	}{
		{wire.ErrParameterTypeOverflow, ErrorCodeDeltaEncodingOverflow},
		{wire.ErrFilterEndOverflow, ErrorCodeDeltaEncodingOverflow},
		{wire.ErrUnknownParameter, ErrorCodeInvalidParameter},
		{wire.ErrUnknownFilterType, ErrorCodeInvalidParameter},
		{wire.ErrParameterScope, ErrorCodeInvalidParameter},
	} {
		got, ok := sessionParseError(tc.err)
		require.True(t, ok)
		assert.Equal(t, uint64(tc.code), got.Code)
	}
}

func TestIncomingSubscribeDefaults(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	request, _ := acceptSubscribeMessage(t, conn, handler, subscribeMessage())
	assert.Equal(t, DefaultSubscriberPriority, request.SubscriberPriority())
	assert.Equal(t, GroupOrderPublisher, request.GroupOrder())
	assert.False(t, request.Paused())
	assert.Zero(t, request.SubgroupDeliveryTimeout())
	assert.Zero(t, request.ObjectDeliveryTimeout())
	assert.Zero(t, request.RendezvousTimeout())
	_, ok := request.NewGroupRequest()
	assert.False(t, ok)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestIncomingSubscribeParameters(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	request, _ := acceptSubscribeMessage(t, conn, handler, subscribeMessage(
		wire.Parameter{Type: wire.ParameterTypeObjectDeliveryTimeout, Varint: 300},
		wire.Parameter{Type: wire.ParameterTypeRendezvousTimeout, Varint: 1000},
		wire.Parameter{Type: wire.ParameterTypeSubgroupDeliveryTimeout, Varint: 2000},
		wire.Parameter{Type: wire.ParameterTypePaused, Uint8: 1},
		wire.Parameter{Type: wire.ParameterTypeSubscriberPriority, Uint8: 9},
		wire.Parameter{Type: wire.ParameterTypeGroupOrder, Uint8: 1},
		wire.Parameter{Type: wire.ParameterTypeNewGroupRequest, Varint: 12},
	))
	assert.Equal(t, uint8(9), request.SubscriberPriority())
	assert.Equal(t, GroupOrderAscending, request.GroupOrder())
	assert.True(t, request.Paused())
	require.NoError(t, request.Accept(NoObjects()))
	assert.ErrorIs(t, request.SendDatagram(0, 0, 0, false, nil), ErrSubscriptionPaused)
	assert.ErrorIs(t, request.SendDatagramStatus(0, 0, 0, ObjectStatusEndOfTrack), ErrSubscriptionPaused)
	_, err = request.OpenSubgroup(0, 0, 0)
	assert.ErrorIs(t, err, ErrSubscriptionPaused)
	assert.Empty(t, conn.datagramsSent())
	assert.Equal(t, 1, conn.openedUniStreams())
	assert.Equal(t, 2*time.Second, request.SubgroupDeliveryTimeout())
	assert.Equal(t, 300*time.Millisecond, request.ObjectDeliveryTimeout())
	assert.Equal(t, time.Second, request.RendezvousTimeout())
	ngr, ok := request.NewGroupRequest()
	assert.True(t, ok)
	assert.Equal(t, uint64(12), ngr)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestIncludePropertiesZero(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)
	request, stream := acceptSubscribeMessage(t, conn, handler, subscribeMessage(
		wire.Parameter{Type: wire.ParameterTypeIncludeProperties, Uint8: 0},
	))
	require.NoError(t, request.Accept(NoObjects(), WithTrackProperties(Property{Type: 2, Value: 7})))
	ok := requestStreamMessage(t, stream.written()).(*wire.SubscribeOk)
	assert.Empty(t, ok.Properties)
	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestUnsupportedFillAndRangeFiltersRejected(t *testing.T) {
	for _, p := range []wire.Parameter{
		{Type: wire.ParameterTypeFillParameters},
		{Type: wire.ParameterTypeSubgroupFilter, Bytes: []byte{0, 1}},
	} {
		conn := newTestConnection(t)
		session, err := NewSession(conn, "")
		require.NoError(t, err)
		_, stream := conn.acceptStreamCapturing(encodeControlMessage(t, subscribeMessage(p)))
		<-stream.closed
		msg := requestStreamMessage(t, stream.written()).(*wire.RequestError)
		assert.Equal(t, uint64(RequestErrorCodeNotSupported), msg.ErrorCode)
		session.CloseWithError(0, "closing")
		goleak.VerifyNone(t)
	}
}

func TestIncomingSubscribeInvalidParametersCloseSession(t *testing.T) {
	cases := map[string][]wire.Parameter{
		"group order out of range": {{Type: wire.ParameterTypeGroupOrder, Uint8: 3}},
		"paused out of range":      {{Type: wire.ParameterTypePaused, Uint8: 2}},
		"wrong scope":              {{Type: wire.ParameterTypeExpires, Varint: 1}},
		"duplicate": {
			{Type: wire.ParameterTypeSubscriberPriority, Uint8: 1},
			{Type: wire.ParameterTypeSubscriberPriority, Uint8: 2},
		},
		"unknown": {{Type: 0x3e}},
	}
	for name, params := range cases {
		t.Run(name, func(t *testing.T) {
			conn := newTestConnection(t)
			handler := NewMockHandler(conn.ctrl)
			session, err := NewSession(conn, "", WithHandler(handler))
			require.NoError(t, err)

			conn.acceptStream(encodeControlMessage(t, subscribeMessage(params...)))
			requireSessionError(t, session, ErrorCodeInvalidParameter)

			session.CloseWithError(0, "closing")
			goleak.VerifyNone(t)
		})
	}
}

func TestAcceptSendsParameters(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	request, stream := acceptSubscribe(t, conn, handler)
	require.NoError(t, request.Accept(LargestObject(Location{Group: 5, Object: 6}),
		WithTrackAlias(17),
		WithExpires(time.Minute),
		WithTrackProperties(Property{Type: 2, Value: 1}, Property{Type: 5, Bytes: []byte("x")}),
	))

	ok, isOk := requestStreamMessage(t, stream.written()).(*wire.SubscribeOk)
	require.True(t, isOk)
	assert.Equal(t, uint64(17), ok.TrackAlias)
	require.NoError(t, wire.ValidateParameters(wire.ScopeSubscribeOk, ok.Parameters))
	assert.ElementsMatch(t, []wire.Parameter{
		{Type: wire.ParameterTypeExpires, Varint: 60000},
		{Type: wire.ParameterTypeLargestObject, Location: wire.Location{Group: 5, Object: 6}},
	}, ok.Parameters)
	assert.Equal(t, []wire.KeyValuePair{
		{Type: 2, Varint: 1},
		{Type: 5, Bytes: []byte("x")},
	}, ok.Properties)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestAcceptLargestObjectAtOrigin(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	request, stream := acceptSubscribe(t, conn, handler)
	require.NoError(t, request.Accept(LargestObject(Location{})))
	ok := requestStreamMessage(t, stream.written()).(*wire.SubscribeOk)
	largest, present := wire.LocationParameterValue(ok.Parameters, wire.ParameterTypeLargestObject)
	assert.True(t, present)
	assert.Equal(t, wire.Location{}, largest)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestAcceptEmptyTrackOmitsLargestObject(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	request, stream := acceptSubscribe(t, conn, handler)
	require.NoError(t, request.Accept(NoObjects()))
	ok := requestStreamMessage(t, stream.written()).(*wire.SubscribeOk)
	_, present := wire.LocationParameterValue(ok.Parameters, wire.ParameterTypeLargestObject)
	assert.False(t, present)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestAcceptTwiceFails(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	request, stream := acceptSubscribe(t, conn, handler)
	require.NoError(t, request.Accept(NoObjects(), WithTrackAlias(17)))
	written := len(stream.written())
	assert.ErrorIs(t, request.Accept(NoObjects(), WithTrackAlias(18)), errSubscriptionAccepted)
	assert.Len(t, stream.written(), written)

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}

func TestAcceptOptionErrorSendsNothing(t *testing.T) {
	conn := newTestConnection(t)
	handler := NewMockHandler(conn.ctrl)
	session, err := NewSession(conn, "", WithHandler(handler))
	require.NoError(t, err)

	request, stream := acceptSubscribe(t, conn, handler)
	assert.Error(t, request.Accept(NoObjects(), WithTrackAlias(17), WithExpires(-time.Second)))
	assert.Empty(t, stream.written())
	require.NoError(t, request.Accept(NoObjects(), WithTrackAlias(17)))

	session.CloseWithError(0, "closing")
	goleak.VerifyNone(t)
}
