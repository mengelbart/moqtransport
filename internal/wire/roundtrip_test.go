package wire

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/mengelbart/moqtransport/varint"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func kvps() []KeyValuePair {
	return []KeyValuePair{
		{Type: 2, Varint: 4200},
		{Type: 3, Bytes: []byte("value")},
	}
}

// params covers every parameter encoding.
func params() []Parameter {
	return []Parameter{
		{Type: ParameterTypeObjectDeliveryTimeout, Varint: 4200},
		{Type: ParameterTypeAuthorizationToken, Bytes: []byte("value")},
		{Type: ParameterTypeLargestObject, Location: Location{Group: 1, Object: 2}},
		{Type: ParameterTypeSubscriberPriority, Uint8: 200},
		{Type: ParameterTypeTrackNamespacePrefix, Namespace: [][]byte{[]byte("ns"), []byte("sub")}},
	}
}

func roundTripCases() []struct {
	name       string
	streamType StreamType
	msg        ControlMessage
} {
	return []struct {
		name       string
		streamType StreamType
		msg        ControlMessage
	}{
		{"Setup", StreamTypeControl, &Setup{Options: kvps()}},
		{"GoAway", StreamTypeControl, &GoAway{NewSessionURI: "moqt://example", Timeout: 17}},

		{"GoAway", StreamTypeRequest, &GoAway{NewSessionURI: "moqt://example", Timeout: 17}},
		{"Subscribe", StreamTypeRequest, &Subscribe{
			RequestID:      7,
			TrackNamespace: [][]byte{[]byte("ns"), []byte("sub")},
			TrackName:      []byte("track"),
			Parameters:     params(),
		}},
		{"SubscribeOk", StreamTypeRequest, &SubscribeOk{TrackAlias: 9, Parameters: params(), Properties: kvps()}},
		{"Publish", StreamTypeRequest, &Publish{
			RequestID:      7,
			TrackNamespace: [][]byte{[]byte("ns")},
			TrackName:      []byte("track"),
			TrackAlias:     9,
			Parameters:     params(),
			Properties:     kvps(),
		}},
		{"PublishDone", StreamTypeRequest, &PublishDone{StatusCode: 2, StreamCount: 11, ErrorReason: "done"}},
		{"Fetch", StreamTypeRequest, &Fetch{
			RequestID:      7,
			TrackNamespace: [][]byte{[]byte("ns"), []byte("sub")},
			TrackName:      []byte("track"),
			Parameters:     params(),
		}},
		{"TrackStatus", StreamTypeRequest, &TrackStatus{
			RequestID:      7,
			TrackNamespace: [][]byte{[]byte("ns")},
			TrackName:      []byte("track"),
			Parameters:     params(),
		}},
		{"PublishNamespace", StreamTypeRequest, &PublishNamespace{
			RequestID:      7,
			TrackNamespace: [][]byte{[]byte("ns")},
			Parameters:     params(),
		}},
		{"SubscribeNamespace", StreamTypeRequest, &SubscribeNamespace{
			RequestID:            7,
			TrackNamespacePrefix: [][]byte{[]byte("ns")},
			Parameters:           params(),
		}},
		{"SubscribeTracks", StreamTypeRequest, &SubscribeTracks{
			RequestID:            7,
			TrackNamespacePrefix: [][]byte{[]byte("ns")},
			Parameters:           params(),
		}},
		{"Namespace", StreamTypeRequest, &Namespace{TrackNamespaceSuffix: [][]byte{[]byte("a"), []byte("b")}, Parameters: params()}},
		{"NamespaceDone", StreamTypeRequest, &NamespaceDone{TrackNamespaceSuffix: [][]byte{[]byte("a")}}},
		{"PublishSkipped", StreamTypeRequest, &PublishSkipped{
			TrackNamespaceSuffix: [][]byte{[]byte("a")},
			TrackName:            []byte("track"),
		}},
		{"PublishStateNotify", StreamTypeRequest, &PublishStateNotify{Parameters: params()}},
		{"RequestUpdate", StreamTypeRequest, &RequestUpdate{RequestID: 7, Parameters: params()}},
		{"RequestOk", StreamTypeRequest, &RequestOk{Parameters: params(), Properties: kvps()}},
		{"RequestError", StreamTypeRequest, &RequestError{ErrorCode: 3, RetryInterval: 8, ErrorReason: "nope", Details: []KeyValuePair{}}},
		{"RequestErrorRedirect", StreamTypeRequest, &RequestError{
			ErrorCode:     0x34,
			RetryInterval: 8,
			ErrorReason:   "elsewhere",
			Details: []KeyValuePair{RedirectDetail(Redirect{
				ConnectURI:     "moqt://example",
				TrackNamespace: [][]byte{[]byte("a"), []byte("b")},
				TrackName:      []byte("track"),
			})},
		}},
		{"RequestErrorRedirectEmpty", StreamTypeRequest, &RequestError{
			ErrorCode: 0x34,
			Details:   []KeyValuePair{RedirectDetail(Redirect{TrackNamespace: [][]byte{}})},
		}},

		{"FetchHeader", StreamTypeData, &FetchHeader{RequestID: 42}},
		{"Padding", StreamTypeData, &Padding{}},
		{"SubgroupHeader", StreamTypeData, NewSubgroupHeader(4, 7, 9, 200)},
	}
}

func encode(t *testing.T, msg ControlMessage) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, NewAppender(&buf, 23).Write(msg))
	return buf.Bytes()
}

// readObject reads the next message and saves an object payload into the
// object.Payload field.
func readObject(t *testing.T, p *Parser) (ControlMessage, error) {
	t.Helper()
	msg, err := p.Read()
	if err != nil {
		return nil, err
	}
	switch o := msg.(type) {
	case *SubgroupObject:
		o.Payload, err = drainPayload(o.PayloadReader)
		o.PayloadReader = nil
	case *FetchObject:
		o.Payload, err = drainPayload(o.PayloadReader)
		o.PayloadReader = nil
	}
	if err != nil {
		return nil, err
	}
	return msg, nil
}

func drainPayload(r io.Reader) ([]byte, error) {
	payload, err := io.ReadAll(r)
	if err != nil || len(payload) == 0 {
		return nil, err
	}
	return payload, nil
}

func mustParser(t *testing.T, r io.Reader, version uint64, streamType StreamType) *Parser {
	t.Helper()
	p, err := NewParser(r, version, streamType)
	require.NoError(t, err)
	return p
}

func TestMessageRoundTrip(t *testing.T) {
	for _, tc := range roundTripCases() {
		t.Run(tc.name, func(t *testing.T) {
			encoded := encode(t, tc.msg)

			got, err := mustParser(t, bytes.NewReader(encoded), 23, tc.streamType).Read()
			require.NoError(t, err)
			assert.Equal(t, tc.msg, got)
		})
	}
}

func deltaPairs() []KeyValuePair {
	return []KeyValuePair{
		{Type: 2, Varint: 4200},
		{Type: 77, Bytes: []byte("value")},
		{Type: 77, Bytes: []byte("other")},
	}
}

// deltaPairBytes is the delta encoding of deltaPairs, without any framing.
var deltaPairBytes = []byte{
	0x02, 0x90, 0x68, // delta 2, type 2: varint 4200
	0x4b, 0x05, 'v', 'a', 'l', 'u', 'e', // delta 75, type 77: five bytes
	0x00, 0x05, 'o', 't', 'h', 'e', 'r', // delta 0, type 77: five bytes
}

func TestSetupOptionsBytes(t *testing.T) {
	msg := &Setup{Options: deltaPairs()}

	assert.Equal(t, deltaPairBytes, msg.append_v23(nil))

	got, err := mustParser(t, bytes.NewReader(encode(t, msg)), 23, StreamTypeControl).Read()
	require.NoError(t, err)
	assert.Equal(t, msg, got)
}

func TestDraft23SetupLimitOptionsBytes(t *testing.T) {
	msg := &Setup{Options: []KeyValuePair{
		{Type: SetupOptionTypeMaxFilterRanges, Varint: 64},
		{Type: SetupOptionTypeMaxRequestUpdates, Varint: 300},
		MaxControlMessageSizeOption(65535),
	}}
	want := []byte{0x06, 0x40, 0x02, 0x81, 0x2c, 0x01, 0x03, 0xc0, 0xff, 0xff}
	assert.Equal(t, want, msg.append_v23(nil))
	got, err := mustParser(t, bytes.NewReader(encode(t, msg)), 23, StreamTypeControl).Read()
	require.NoError(t, err)
	assert.Equal(t, msg, got)
}

func TestParameterListBytes(t *testing.T) {
	msg := &RequestUpdate{RequestID: 7, Parameters: []Parameter{
		{Type: ParameterTypeSubscriberPriority, Uint8: 200},
		{Type: ParameterTypeAuthorizationToken, Bytes: []byte("value")},
		{Type: ParameterTypeAuthorizationToken, Bytes: []byte("other")},
		{Type: ParameterTypeObjectDeliveryTimeout, Varint: 4200},
		{Type: ParameterTypeLargestObject, Location: Location{Group: 1, Object: 2}},
		{Type: ParameterTypeTrackNamespacePrefix, Namespace: [][]byte{[]byte("ns")}},
	}}

	want := []byte{
		0x07, 0x06, // request ID, number of parameters
		0x02, 0x90, 0x68, // delta 2, OBJECT_DELIVERY_TIMEOUT: varint 4200
		0x01, 0x05, 'v', 'a', 'l', 'u', 'e', // delta 1, AUTHORIZATION_TOKEN: five bytes
		0x00, 0x05, 'o', 't', 'h', 'e', 'r', // delta 0, AUTHORIZATION_TOKEN: five bytes
		0x06, 0x01, 0x02, // delta 6, LARGEST_OBJECT: group 1, object 2
		0x17, 0xc8, // delta 23, SUBSCRIBER_PRIORITY: uint8 200
		0x14, 0x01, 0x02, 'n', 's', // delta 20, TRACK_NAMESPACE_PREFIX: one tuple
	}
	assert.Equal(t, want, msg.append_v23(nil))

	sorted := &RequestUpdate{RequestID: 7, Parameters: []Parameter{
		msg.Parameters[3], msg.Parameters[1], msg.Parameters[2], msg.Parameters[4], msg.Parameters[0], msg.Parameters[5],
	}}
	got, err := mustParser(t, bytes.NewReader(encode(t, msg)), 23, StreamTypeRequest).Read()
	require.NoError(t, err)
	assert.Equal(t, sorted, got)
}

func TestDraft23ControlMessageBytes(t *testing.T) {
	tests := []struct {
		name string
		msg  ControlMessage
		body []byte
	}{
		{"GoAway", &GoAway{NewSessionURI: "x", Timeout: 3}, []byte{1, 'x', 3}},
		{"Fetch", &Fetch{RequestID: 7, TrackNamespace: [][]byte{[]byte("n")}, TrackName: []byte("t"), Parameters: []Parameter{}}, []byte{7, 1, 1, 'n', 1, 't', 0}},
		{"Namespace", &Namespace{TrackNamespaceSuffix: [][]byte{[]byte("n")}, Parameters: []Parameter{{Type: ParameterTypeExpires, Varint: 4}}}, []byte{1, 1, 'n', 1, 8, 4}},
		{"PublishSkipped", &PublishSkipped{TrackNamespaceSuffix: [][]byte{[]byte("n")}, TrackName: []byte("t")}, []byte{1, 1, 'n', 1, 't'}},
		{"PublishStateNotify", &PublishStateNotify{Parameters: []Parameter{{Type: ParameterTypeLargestObject, Location: Location{Group: 3, Object: 4}}}}, []byte{1, 9, 3, 4}},
		{"RequestError", &RequestError{ErrorCode: 0x34, RetryInterval: 1, ErrorReason: "x", Details: []KeyValuePair{
			RedirectDetail(Redirect{ConnectURI: "u", TrackNamespace: [][]byte{[]byte("n")}, TrackName: []byte("t")}),
			{Type: RequestErrorDetailUnsupportedProperty, Varint: 7},
			{Type: RequestErrorDetailUnsupportedProperty, Varint: 8},
			{Type: 5, Bytes: []byte("a")},
			{Type: 5, Bytes: []byte("b")},
		}}, []byte{0x34, 1, 1, 'x', 1, 7, 1, 'u', 1, 1, 'n', 1, 't', 1, 7, 0, 8, 3, 1, 'a', 0, 1, 'b'}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encoded := encode(t, tt.msg)
			expected := varint.Append(nil, uint64(tt.msg.Type()))
			expected = varint.Append(expected, uint64(len(tt.body)))
			expected = append(expected, tt.body...)
			require.Equal(t, expected, encoded)
			got, err := mustParser(t, bytes.NewReader(expected), 23, StreamTypeRequest).Read()
			require.NoError(t, err)
			require.Equal(t, tt.msg, got)
		})
	}
}

func TestReservedControlMessageTypes(t *testing.T) {
	for _, typ := range []byte{0x18, 0x1e} {
		_, err := mustParser(t, bytes.NewReader([]byte{typ, 0}), 23, StreamTypeRequest).Read()
		require.Error(t, err)
	}
}

func TestReasonPhraseLength(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  func(string) ControlMessage
	}{
		{"RequestError", func(reason string) ControlMessage { return &RequestError{ErrorReason: reason} }},
		{"PublishDone", func(reason string) ControlMessage { return &PublishDone{ErrorReason: reason} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, length := range []int{1023, 1024, 1025} {
				msg := tc.msg(strings.Repeat("x", length))
				body := msg.append_v23(nil)
				raw := varint.Append(nil, uint64(msg.Type()))
				raw = varint.Append(raw, uint64(len(body)))
				raw = append(raw, body...)
				_, err := mustParser(t, bytes.NewReader(raw), 23, StreamTypeRequest).Read()
				var output bytes.Buffer
				writeErr := NewAppender(&output, 23).Write(msg)
				if length > 1024 {
					require.ErrorIs(t, err, ErrFieldLengthExceeded)
					require.ErrorIs(t, writeErr, ErrFieldLengthExceeded)
					require.Empty(t, output.Bytes())
				} else {
					require.NoError(t, err)
					require.NoError(t, writeErr)
				}
			}
		})
	}
}

// TestMessageTruncated cuts every encoding at every prefix. io.EOF means only
// that no byte of a message was read, so it is expected at offset 0 and nowhere
// else: once a message has begun, ending early is io.ErrUnexpectedEOF.
func TestMessageTruncated(t *testing.T) {
	for _, tc := range roundTripCases() {
		t.Run(tc.name, func(t *testing.T) {
			encoded := encode(t, tc.msg)
			for i := range encoded {
				want := io.ErrUnexpectedEOF
				if i == 0 {
					want = io.EOF
				}
				_, err := mustParser(t, bytes.NewReader(encoded[:i]), 23, tc.streamType).Read()
				assert.ErrorIs(t, err, want, fmt.Sprintf("truncated to %v of %v bytes", i, len(encoded)))
			}
		})
	}
}

// TestParseBodyLongerThanMessage rejects a body the parser under-reads, whose
// leftover bytes would otherwise stay in the stream and desync every message
// after it.
func TestParseBodyLongerThanMessage(t *testing.T) {
	msg := &GoAway{NewSessionURI: "moqt://example", Timeout: 17}
	body := msg.append_v23(nil)

	encoded := varint.Append(nil, uint64(msg.Type()))
	encoded = varint.Append(encoded, uint64(len(body)+1))
	encoded = append(encoded, body...)
	encoded = append(encoded, 0xff)

	_, err := mustParser(t, bytes.NewReader(encoded), 23, StreamTypeRequest).Read()
	assert.ErrorIs(t, err, ErrLengthMismatch)
}

func TestNewParserRejectsUnknownStreamType(t *testing.T) {
	_, err := NewParser(bytes.NewReader(nil), 23, StreamType(7))
	assert.Error(t, err)
}

func TestControlMessageVarintLengthOver65535(t *testing.T) {
	msg := &RequestOk{
		Parameters: []Parameter{},
		Properties: []KeyValuePair{
			{Type: 0x79, Bytes: bytes.Repeat([]byte("a"), 35000)},
			{Type: 0x7b, Bytes: bytes.Repeat([]byte("b"), 35000)},
		},
	}

	var buf bytes.Buffer
	require.NoError(t, NewAppender(&buf, 23).Write(msg))

	// Default limit (65535) rejects it with ErrFieldLengthExceeded.
	pDefault, err := NewParser(bytes.NewReader(buf.Bytes()), 23, StreamTypeRequest)
	require.NoError(t, err)
	_, err = pDefault.Read()
	assert.ErrorIs(t, err, ErrFieldLengthExceeded)

	// Larger limit accepts it.
	pLarge, err := NewParser(bytes.NewReader(buf.Bytes()), 23, StreamTypeRequest, WithParserMaxControlMessageSize(100000))
	require.NoError(t, err)
	got, err := pLarge.Read()
	require.NoError(t, err)
	assert.Equal(t, msg, got)
}

func TestParseGoAwayURILength(t *testing.T) {
	msg := &GoAway{NewSessionURI: strings.Repeat("x", 8192)}
	for _, streamType := range []StreamType{StreamTypeControl, StreamTypeRequest} {
		p := mustParser(t, bytes.NewReader(encode(t, msg)), 23, streamType)
		got, err := p.Read()
		require.NoError(t, err)
		assert.Equal(t, msg, got)

		// Supply the oversized declaration without a URI body.
		body := varint.Append(nil, 8193)
		raw := varint.Append(nil, uint64(ControlMessageTypeGoAway))
		raw = varint.Append(raw, uint64(len(body)))
		_, err = mustParser(t, bytes.NewReader(append(raw, body...)), 23, streamType).Read()
		require.ErrorIs(t, err, ErrFieldLengthExceeded)
	}
}

func TestAppenderMaxControlMessageSize(t *testing.T) {
	msg := &GoAway{NewSessionURI: "moqt://example.com/path", Timeout: 10}
	var buf bytes.Buffer
	appender := NewAppender(&buf, 23, WithAppenderMaxControlMessageSize(func() uint64 { return 5 }))
	err := appender.Write(msg)
	assert.ErrorIs(t, err, ErrControlMessageTooLarge)
	assert.Empty(t, buf.Bytes())
}

func TestParseBodyShorterThanDeclaredLength(t *testing.T) {
	msg := &GoAway{NewSessionURI: "moqt://example", Timeout: 17}
	body := msg.append_v23(nil)
	require.Greater(t, len(body), 3)

	encoded := varint.Append(nil, uint64(msg.Type()))
	encoded = varint.Append(encoded, 3) // smaller than actual body
	encoded = append(encoded, body...)

	_, err := mustParser(t, bytes.NewReader(encoded), 23, StreamTypeRequest).Read()
	assert.ErrorIs(t, err, ErrLengthMismatch)
}
