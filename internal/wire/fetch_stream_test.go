package wire

import (
	"bytes"
	"io"
	"math"
	"testing"

	"github.com/mengelbart/moqtransport/varint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFetchStreamBytes(t *testing.T) {
	var buf bytes.Buffer
	appender := NewAppender(&buf, 23)

	require.NoError(t, appender.Write(&FetchHeader{RequestID: 42}))

	first := &FetchObject{
		GroupIDDelta:      1,
		SubgroupID:        9,
		ObjectIDDelta:     0,
		PublisherPriority: 200,
		Payload:           []byte("ab"),
	}
	first.SetHasGroupIDDelta(true)
	first.SetSubgroupIDMode(FetchSubgroupIDModeExplicit)
	first.SetHasObjectIDDelta(true)
	first.SetHasPriority(true)
	require.NoError(t, appender.Write(first))

	require.NoError(t, appender.Write(&FetchObject{Payload: []byte("c")}))
	require.NoError(t, appender.Write(NewEndOfNonExistentRange(2, 5)))
	require.NoError(t, appender.Write(NewEndOfGoneRange(1, 2)))
	require.NoError(t, appender.Write(NewEndOfGroup()))
	require.NoError(t, appender.Write(NewEndOfTrack()))

	assert.Equal(t, []byte{
		0x05, // FETCH_HEADER
		0x2a, // request ID

		0x1f, // flags: group delta, subgroup ID mode 0b11, object delta, priority
		0x01, // group ID delta
		0x09, // subgroup ID
		0x00, // object ID delta
		200,  // publisher priority
		0x02, 'a', 'b',

		0x00, // flags: subgroup ID mode 0b00, nothing present
		0x01, 'c',

		// End of range indicators carry both deltas and a zero payload length.
		0x80, 0x8c, // flags: end of non-existent range
		0x02,       // group ID delta
		0x05,       // object ID delta
		0x00,       // payload length
		0x84, 0x0c, // flags: end of gone range
		0x01,       // group ID delta
		0x02,       // object ID delta
		0x00,       // payload length
		0x80, 0x80, // flags: end of group
		0x80, 0x81, // flags: end of track
	}, buf.Bytes())
}

// fetchObjects covers every serialization flag, one combination per object.
func fetchObjects() []*FetchObject {
	explicit := &FetchObject{
		GroupIDDelta:      1,
		SubgroupID:        9,
		ObjectIDDelta:     0,
		PublisherPriority: 200,
		Payload:           []byte("hello"),
	}
	explicit.SetHasGroupIDDelta(true)
	explicit.SetSubgroupIDMode(FetchSubgroupIDModeExplicit)
	explicit.SetHasObjectIDDelta(true)
	explicit.SetHasPriority(true)

	prior := &FetchObject{ObjectIDDelta: 3, Payload: []byte("world")}
	prior.SetSubgroupIDMode(FetchSubgroupIDModePrior)
	prior.SetHasObjectIDDelta(true)

	priorPlusOne := &FetchObject{Payload: []byte("!")}
	priorPlusOne.SetSubgroupIDMode(FetchSubgroupIDModePriorPlusOne)

	properties := &FetchObject{
		Properties: []KeyValuePair{
			{Type: 1, Bytes: []byte("A")},
			{Type: 2, Varint: 42},
		},
		Payload: []byte("ab"),
	}
	properties.SetHasProperties(true)

	// A datagram object has no subgroup ID, the mode bits are ignored.
	datagram := &FetchObject{Payload: []byte("d")}
	datagram.SetDatagram(true)
	datagram.SetSubgroupIDMode(FetchSubgroupIDModeExplicit)

	return []*FetchObject{
		explicit,
		prior,
		priorPlusOne,
		properties,
		datagram,
		{}, // an empty object, every field absent
		NewEndOfNonExistentRange(2, 5),
		NewEndOfUnknownRange(0, 1),
	}
}

func TestFetchStreamRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	appender := NewAppender(&buf, 23)

	header := &FetchHeader{RequestID: 42}
	require.NoError(t, appender.Write(header))

	objects := fetchObjects()
	for _, o := range objects {
		require.NoError(t, appender.Write(o))
	}

	parser := mustParser(t, &buf, 23, StreamTypeData)

	msg, err := parser.Read()
	require.NoError(t, err)
	assert.Equal(t, header, msg)

	for i, want := range objects {
		msg, err := readObject(t, parser)
		require.NoError(t, err, "object %v", i)
		// The decoded IDs and inherited fields are checked by
		// TestFetchStreamDecode, they differ from the written values.
		assert.Equal(t, stripDecoded(want), stripDecoded(msg.(*FetchObject)), "object %v", i)
	}

	_, err = parser.Read()
	assert.ErrorIs(t, err, io.EOF)
}

// stripDecoded zeroes the fields the parser fills in from the prior objects
// and the deltas, so that written and parsed objects can be compared.
func stripDecoded(o *FetchObject) *FetchObject {
	c := *o
	c.GroupID, c.ObjectID, c.SubgroupID, c.PublisherPriority = 0, 0, 0, 0
	return &c
}

func TestParseInvalidSerializationFlags(t *testing.T) {
	cases := map[string]struct {
		flags  uint64
		fields []byte
	}{
		// No field is present.
		"256": {flags: 0x100, fields: []byte{0x00}},
		// Group delta, object delta, priority, properties and a payload length.
		// The datagram bit suppresses the subgroup ID.
		"255": {flags: 0xff, fields: []byte{0x00, 0x00, 0x00, 0x00, 0x00}},
		// An undefined indicator.
		"130": {flags: 0x82, fields: []byte{0x00}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			buf := []byte{0x05, 0x2a} // FETCH_HEADER
			buf = varint.Append(buf, tc.flags)
			buf = append(buf, tc.fields...)

			parser := mustParser(t, bytes.NewReader(buf), 23, StreamTypeData)

			_, err := parser.Read()
			require.NoError(t, err)

			_, err = parser.Read()
			assert.ErrorIs(t, err, errInvalidSerializationFlags)
			assert.ErrorIs(t, err, ErrMalformedObject)
		})
	}
}

func TestParseTruncatedFetchObject(t *testing.T) {
	full := []byte{
		0x05, 0x2a, // FETCH_HEADER
		0x3f,            // flags: group delta, subgroup mode 0b11, object delta, priority, properties
		0x01,            // group ID delta
		0x09,            // subgroup ID
		0x00,            // object ID delta
		200,             // publisher priority
		0x03,            // properties length in bytes
		0x01, 0x01, 'A', // property type delta 1, type 1: one byte, 'A'
		0x02, 'a', 'b', // payload
	}
	for i := 3; i < len(full); i++ {
		parser := mustParser(t, bytes.NewReader(full[:i]), 23, StreamTypeData)

		_, err := parser.Read()
		require.NoError(t, err, "truncated after %v bytes", i)

		// A truncation inside the payload only shows up when it is read.
		_, err = readObject(t, parser)
		assert.ErrorIs(t, err, io.ErrUnexpectedEOF, "truncated after %v bytes", i)
	}
}

func TestParseFetchObjectLargePropertiesLength(t *testing.T) {
	buf := []byte{0x05, 0x2a} // FETCH_HEADER
	buf = append(buf, 0x20)   // flags: properties present
	buf = varint.Append(buf, 1<<40)

	parser := mustParser(t, bytes.NewReader(buf), 23, StreamTypeData)

	_, err := parser.Read()
	require.NoError(t, err)

	_, err = parser.Read()
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

// parseFetchObjects writes a fetch stream and parses its objects back with
// the given group order.
func parseFetchObjects(t *testing.T, groupOrder uint8, objects ...*FetchObject) ([]*FetchObject, error) {
	t.Helper()
	var buf bytes.Buffer
	appender := NewAppender(&buf, 23)
	require.NoError(t, appender.Write(&FetchHeader{RequestID: 42}))
	for _, o := range objects {
		require.NoError(t, appender.Write(o))
	}
	parser, err := NewParser(&buf, 23, StreamTypeData)
	require.NoError(t, err)
	_, err = parser.Read() // FETCH_HEADER
	require.NoError(t, err)
	require.NoError(t, parser.SetFetchGroupOrder(groupOrder))

	var got []*FetchObject
	for range objects {
		msg, err := readObject(t, parser)
		if err != nil {
			return got, err
		}
		got = append(got, msg.(*FetchObject))
	}
	return got, nil
}

// fetchObject builds the first object of a stream: both deltas carry the
// absolute IDs.
func fetchObject(groupID, objectID, subgroupID uint64, priority uint8) *FetchObject {
	o := &FetchObject{
		GroupIDDelta:      groupID,
		ObjectIDDelta:     objectID,
		SubgroupID:        subgroupID,
		PublisherPriority: priority,
		Payload:           []byte("a"),
	}
	o.SetHasGroupIDDelta(true)
	o.SetHasObjectIDDelta(true)
	o.SetSubgroupIDMode(FetchSubgroupIDModeExplicit)
	o.SetHasPriority(true)
	return o
}

func TestFetchStreamDecode(t *testing.T) {
	cases := map[string]struct {
		groupOrder uint8
		objects    []*FetchObject
		assert     func(t *testing.T, got []*FetchObject)
		err        error
	}{
		"deltas from prior object": {
			groupOrder: GroupOrderAscending,
			objects: []*FetchObject{
				fetchObject(3, 7, 2, 100),
				// No deltas: group unchanged, object plus one, subgroup and
				// priority inherited.
				{},
				// Group delta absent, object delta present: prior + delta + 2.
				func() *FetchObject {
					o := &FetchObject{ObjectIDDelta: 4, Payload: []byte("b")}
					o.SetHasObjectIDDelta(true)
					o.SetSubgroupIDMode(FetchSubgroupIDModePriorPlusOne)
					return o
				}(),
			},
			assert: func(t *testing.T, got []*FetchObject) {
				require.Len(t, got, 3)
				assert.Equal(t, []uint64{3, 3, 3}, []uint64{got[0].GroupID, got[1].GroupID, got[2].GroupID})
				assert.Equal(t, []uint64{7, 8, 14}, []uint64{got[0].ObjectID, got[1].ObjectID, got[2].ObjectID})
				assert.Equal(t, []uint64{2, 0, 1}, []uint64{got[0].SubgroupID, got[1].SubgroupID, got[2].SubgroupID})
				assert.Equal(t, []uint8{100, 100, 100}, []uint8{got[0].PublisherPriority, got[1].PublisherPriority, got[2].PublisherPriority})
			},
		},
		"descending group order": {
			groupOrder: GroupOrderDescending,
			objects: []*FetchObject{
				fetchObject(5, 0, 1, 10),
				// Group delta 1: prior - (delta + 1).
				func() *FetchObject {
					o := &FetchObject{GroupIDDelta: 1, ObjectIDDelta: 9}
					o.SetHasGroupIDDelta(true)
					o.SetHasObjectIDDelta(true)
					return o
				}(),
			},
			assert: func(t *testing.T, got []*FetchObject) {
				require.Len(t, got, 2)
				assert.Equal(t, uint64(3), got[1].GroupID)
				assert.Equal(t, uint64(9), got[1].ObjectID)
			},
		},
		"first object without both deltas": {
			groupOrder: GroupOrderAscending,
			objects:    []*FetchObject{{Payload: []byte("a")}},
			err:        ErrMalformedObject,
		},
		"subgroup ID mode prior without prior object": {
			groupOrder: GroupOrderAscending,
			objects: func() []*FetchObject {
				o := fetchObject(1, 2, 0, 3)
				o.SetSubgroupIDMode(FetchSubgroupIDModePrior)
				return []*FetchObject{o}
			}(),
			err: ErrMalformedObject,
		},
		"priority without prior object": {
			groupOrder: GroupOrderAscending,
			objects: func() []*FetchObject {
				o := fetchObject(1, 2, 4, 0)
				o.SetHasPriority(false)
				return []*FetchObject{o}
			}(),
			err: ErrMalformedObject,
		},
		"end of range as first entry is absolute": {
			groupOrder: GroupOrderAscending,
			objects: []*FetchObject{
				NewEndOfNonExistentRange(4, 9),
				// Group delta 0, object delta absolute in the new group. The
				// indicator carries no priority, so the object must.
				func() *FetchObject {
					o := &FetchObject{GroupIDDelta: 0, ObjectIDDelta: 5, PublisherPriority: 7}
					o.SetHasGroupIDDelta(true)
					o.SetHasObjectIDDelta(true)
					o.SetHasPriority(true)
					o.SetSubgroupIDMode(FetchSubgroupIDModeExplicit)
					o.SubgroupID = 6
					return o
				}(),
			},
			assert: func(t *testing.T, got []*FetchObject) {
				require.Len(t, got, 2)
				assert.Equal(t, uint64(4), got[0].GroupID)
				assert.Equal(t, uint64(9), got[0].ObjectID)
				// The object follows the indicator: group prior + delta + 1.
				assert.Equal(t, uint64(5), got[1].GroupID)
				assert.Equal(t, uint64(5), got[1].ObjectID)
				assert.Equal(t, uint64(6), got[1].SubgroupID)
			},
		},
		"end of range deltas and prior object fields": {
			groupOrder: GroupOrderAscending,
			objects: []*FetchObject{
				fetchObject(1, 0, 4, 50),
				// Group delta 0: object is prior + delta + 1.
				NewEndOfUnknownRange(0, 2),
				// Subgroup ID and priority come from the last real object.
				func() *FetchObject {
					o := &FetchObject{Payload: []byte("b")}
					o.SetSubgroupIDMode(FetchSubgroupIDModePrior)
					return o
				}(),
			},
			assert: func(t *testing.T, got []*FetchObject) {
				require.Len(t, got, 3)
				assert.Equal(t, uint64(1), got[1].GroupID)
				assert.Equal(t, uint64(3), got[1].ObjectID)
				assert.Equal(t, uint64(1), got[2].GroupID)
				assert.Equal(t, uint64(4), got[2].ObjectID)
				assert.Equal(t, uint64(4), got[2].SubgroupID)
				assert.Equal(t, uint8(50), got[2].PublisherPriority)
			},
		},
		"end of range descending": {
			groupOrder: GroupOrderDescending,
			objects: []*FetchObject{
				fetchObject(5, 0, 1, 10),
				NewEndOfTimedOutRange(2, 3),
			},
			assert: func(t *testing.T, got []*FetchObject) {
				require.Len(t, got, 2)
				assert.Equal(t, uint64(3), got[1].GroupID)
				assert.Equal(t, uint64(3), got[1].ObjectID)
			},
		},
		"end of group and end of track": {
			groupOrder: GroupOrderAscending,
			objects: []*FetchObject{
				fetchObject(2, 7, 1, 9),
				NewEndOfGroup(),
				func() *FetchObject {
					o := &FetchObject{GroupIDDelta: 0, ObjectIDDelta: 3, SubgroupID: 8}
					o.SetHasGroupIDDelta(true)
					o.SetHasObjectIDDelta(true)
					o.SetSubgroupIDMode(FetchSubgroupIDModeExplicit)
					return o
				}(),
				NewEndOfTrack(),
				func() *FetchObject {
					o := &FetchObject{GroupIDDelta: 1, ObjectIDDelta: 8, SubgroupID: 2}
					o.SetHasGroupIDDelta(true)
					o.SetHasObjectIDDelta(true)
					o.SetSubgroupIDMode(FetchSubgroupIDModeExplicit)
					return o
				}(),
			},
			assert: func(t *testing.T, got []*FetchObject) {
				require.Len(t, got, 5)
				// End of Group: the prior object ID becomes 2^64-1.
				assert.Equal(t, uint64(2), got[1].GroupID)
				assert.Equal(t, uint64(math.MaxUint64), got[1].ObjectID)
				assert.Equal(t, uint64(3), got[2].GroupID)
				assert.Equal(t, uint64(3), got[2].ObjectID)
				assert.Equal(t, uint64(math.MaxUint64), got[3].ObjectID)
				assert.Equal(t, uint64(5), got[4].GroupID)
				assert.Equal(t, uint64(8), got[4].ObjectID)
			},
		},
		"end of group as first entry": {
			groupOrder: GroupOrderAscending,
			objects:    []*FetchObject{NewEndOfGroup()},
			err:        ErrMalformedObject,
		},
		"end of track as first entry": {
			groupOrder: GroupOrderAscending,
			objects:    []*FetchObject{NewEndOfTrack()},
			err:        ErrMalformedObject,
		},
		"object ID overflow": {
			groupOrder: GroupOrderAscending,
			objects: []*FetchObject{
				fetchObject(0, math.MaxUint64-1, 0, 1),
				{},
				{}, // prior + 1 overflows
			},
			err: ErrDeltaEncodingOverflow,
		},
		"group ID overflow ascending": {
			groupOrder: GroupOrderAscending,
			objects: []*FetchObject{
				fetchObject(math.MaxUint64, 0, 0, 1),
				func() *FetchObject {
					o := &FetchObject{GroupIDDelta: 0}
					o.SetHasGroupIDDelta(true)
					o.SetHasObjectIDDelta(true)
					return o
				}(),
			},
			err: ErrDeltaEncodingOverflow,
		},
		"group ID underflow descending": {
			groupOrder: GroupOrderDescending,
			objects: []*FetchObject{
				fetchObject(0, 0, 0, 1),
				func() *FetchObject {
					o := &FetchObject{GroupIDDelta: 0}
					o.SetHasGroupIDDelta(true)
					o.SetHasObjectIDDelta(true)
					return o
				}(),
			},
			err: ErrDeltaEncodingOverflow,
		},
		"datagram object ignores subgroup bits": {
			groupOrder: GroupOrderAscending,
			objects: []*FetchObject{
				fetchObject(1, 2, 5, 10),
				func() *FetchObject {
					o := &FetchObject{GroupIDDelta: 0, ObjectIDDelta: 3}
					o.SetHasGroupIDDelta(true)
					o.SetHasObjectIDDelta(true)
					o.SetDatagram(true)
					o.SetSubgroupIDMode(FetchSubgroupIDModeExplicit)
					return o
				}(),
				// The datagram object has no subgroup ID, the prior one
				// survives.
				func() *FetchObject {
					o := &FetchObject{}
					o.SetSubgroupIDMode(FetchSubgroupIDModePrior)
					return o
				}(),
			},
			assert: func(t *testing.T, got []*FetchObject) {
				require.Len(t, got, 3)
				assert.Equal(t, uint64(0), got[1].SubgroupID)
				assert.Equal(t, uint64(5), got[2].SubgroupID)
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := parseFetchObjects(t, tc.groupOrder, tc.objects...)
			if tc.err != nil {
				assert.ErrorIs(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			tc.assert(t, got)
		})
	}
}

func TestSetFetchGroupOrder(t *testing.T) {
	newFetchParser := func(t *testing.T, objects ...*FetchObject) *Parser {
		t.Helper()
		var buf bytes.Buffer
		appender := NewAppender(&buf, 23)
		require.NoError(t, appender.Write(&FetchHeader{RequestID: 1}))
		for _, o := range objects {
			require.NoError(t, appender.Write(o))
		}
		parser, err := NewParser(&buf, 23, StreamTypeData)
		require.NoError(t, err)
		_, err = parser.Read()
		require.NoError(t, err)
		return parser
	}

	t.Run("invalid order", func(t *testing.T) {
		assert.Error(t, newFetchParser(t).SetFetchGroupOrder(3))
	})
	t.Run("before fetch header", func(t *testing.T) {
		parser, err := NewParser(bytes.NewReader(nil), 23, StreamTypeData)
		require.NoError(t, err)
		assert.Error(t, parser.SetFetchGroupOrder(GroupOrderDescending))
	})
	t.Run("after first object", func(t *testing.T) {
		parser := newFetchParser(t, fetchObject(1, 0, 0, 1))
		_, err := readObject(t, parser)
		require.NoError(t, err)
		assert.Error(t, parser.SetFetchGroupOrder(GroupOrderDescending))
	})
}

func TestFetchEndOfRangeNonZeroPayloadLength(t *testing.T) {
	var buf bytes.Buffer
	appender := NewAppender(&buf, 23)
	require.NoError(t, appender.Write(&FetchHeader{RequestID: 1}))
	buf.Write([]byte{0x80, 0x8c, 0x01, 0x02, 0x01, 'x'})
	parser, err := NewParser(&buf, 23, StreamTypeData)
	require.NoError(t, err)
	_, err = parser.Read()
	require.NoError(t, err)
	_, err = parser.Read()
	assert.ErrorIs(t, err, ErrMalformedObject)
}
