package wire

import (
	"io"
	"testing"

	"github.com/mengelbart/moqtransport/varint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDatagramObjectParseLargePropertiesLength(t *testing.T) {
	// typ bit 0 set: the datagram claims to carry properties.
	data := []byte{0x01, 0x00, 0x00, 0x00, 0x00}
	data = varint.Append(data, 1<<40) // properties length in bytes

	m := DatagramObject{}
	err := m.Parse(data)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.Empty(t, m.Properties)
}

func TestDatagramObjectParseTruncatedProperty(t *testing.T) {
	data := []byte{0x01, 0x00, 0x00, 0x00, 0x00}
	data = varint.Append(data, 3) // properties length in bytes
	data = varint.Append(data, 1) // property type 1: length-prefixed bytes
	data = varint.Append(data, 8) // claims 8 bytes
	data = append(data, 'A')

	m := DatagramObject{}
	err := m.Parse(data)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.Empty(t, m.Properties)
}

func TestDatagramObjectParseProperties(t *testing.T) {
	data := []byte{0x01, 0x04, 0x05, 0x06, 0x07}
	data = varint.Append(data, 5) // properties length in bytes
	data = varint.Append(data, 1) // delta 1, type 1: length-prefixed bytes
	data = varint.Append(data, 1)
	data = append(data, 'A')
	data = varint.Append(data, 1) // delta 1, type 2: varint value
	data = varint.Append(data, 42)
	data = append(data, "payload"...)

	m := DatagramObject{}
	err := m.Parse(data)
	assert.NoError(t, err)
	assert.Equal(t, uint64(4), m.TrackAlias)
	assert.Equal(t, uint64(5), m.GroupID)
	assert.Equal(t, uint64(6), m.ObjectID)
	assert.Equal(t, uint8(7), m.PublisherPriority)
	assert.Equal(t, []KeyValuePair{
		{Type: 1, Bytes: []byte("A")},
		{Type: 2, Varint: 42},
	}, m.Properties)
	assert.Equal(t, []byte("payload"), m.ObjectPayload)
}

func TestDatagramObjectParseInvalidType(t *testing.T) {
	for _, typ := range []byte{0x10, 0x22, 0x2B, 0x30, 0x40} {
		m := DatagramObject{}
		assert.ErrorIs(t, m.Parse([]byte{typ, 0x00, 0x00, 0x00, 0x00}), ErrInvalidStreamHeader, "type %#x", typ)
	}
}

func TestDatagramObjectParseEmptyProperties(t *testing.T) {
	data := []byte{0x01, 0x00, 0x00, 0x00, 0x00}
	data = varint.Append(data, 0) // properties length in bytes

	m := DatagramObject{}
	assert.ErrorIs(t, m.Parse(data), ErrMalformedObject)
}

func TestDatagramObjectParsePadding(t *testing.T) {
	// The type is followed by zero or more zero bytes.
	data := varint.Append(nil, uint64(ControlMessageTypePaddingDatagram))
	data = append(data, 0, 0, 0)

	m := DatagramObject{}
	require.NoError(t, m.Parse(data))
	assert.True(t, m.IsPadding())

	// A padding datagram without any padding data is valid.
	m = DatagramObject{}
	require.NoError(t, m.Parse(varint.Append(nil, uint64(ControlMessageTypePaddingDatagram))))
	assert.True(t, m.IsPadding())
}

func TestDatagramObjectParseNonZeroPadding(t *testing.T) {
	// The receiver discards padding data without checking it.
	data := varint.Append(nil, uint64(ControlMessageTypePaddingDatagram))
	data = append(data, 0, 1)

	m := DatagramObject{}
	require.NoError(t, m.Parse(data))
	assert.True(t, m.IsPadding())
}
