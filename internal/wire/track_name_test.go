package wire

import (
	"bytes"
	"testing"

	"github.com/mengelbart/moqtransport/varint"
	"github.com/stretchr/testify/require"
)

func TestParseTrackNameLimits(t *testing.T) {
	field := []byte{1}
	fields := make([][]byte, 32)
	for i := range fields {
		fields[i] = field
	}
	for _, tc := range []struct {
		name string
		msg  ControlMessage
		err  error
	}{
		{"empty namespace", &Subscribe{TrackName: field}, nil},
		{"32 namespace fields", &PublishNamespace{TrackNamespace: fields}, nil},
		{"33 namespace fields", &PublishNamespace{TrackNamespace: append(fields, field)}, ErrInvalidTrackNamespace},
		{"empty namespace field", &Subscribe{TrackNamespace: [][]byte{nil}, TrackName: field}, ErrInvalidTrackNamespace},
		{"namespace at limit", &PublishNamespace{TrackNamespace: [][]byte{make([]byte, 4096)}}, nil},
		{"oversized namespace", &PublishNamespace{TrackNamespace: [][]byte{make([]byte, 2048), make([]byte, 2049)}}, ErrFieldLengthExceeded},
		{"full name at limit", &Subscribe{TrackNamespace: [][]byte{make([]byte, 4095)}, TrackName: field}, nil},
		{"oversized full name", &Subscribe{TrackNamespace: [][]byte{make([]byte, 4096)}, TrackName: field}, ErrFieldLengthExceeded},
		{"empty track name", &Subscribe{TrackNamespace: [][]byte{field}}, ErrEmptyTrackName},
		{"empty skipped track name", &PublishSkipped{}, ErrEmptyTrackName},
		{"empty namespace prefix parameter", &RequestUpdate{Parameters: []Parameter{{Type: ParameterTypeTrackNamespacePrefix}}}, nil},
		{"invalid namespace prefix parameter", &RequestUpdate{Parameters: []Parameter{{
			Type: ParameterTypeTrackNamespacePrefix, Namespace: [][]byte{nil},
		}}}, ErrInvalidTrackNamespace},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := mustParser(t, bytes.NewReader(encode(t, tc.msg)), 23, StreamTypeRequest).Read()
			if tc.err == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.err)
			}
		})
	}
}

func TestParseTrackNameChecksDeclaredLength(t *testing.T) {
	// No track-name bytes follow the length in this SUBSCRIBE.
	body := varint.Append([]byte{0, 1, 1, 'n'}, 4096)
	raw := varint.Append(nil, uint64(ControlMessageTypeSubscribe))
	raw = varint.Append(raw, uint64(len(body)))
	_, err := mustParser(t, bytes.NewReader(append(raw, body...)), 23, StreamTypeRequest).Read()
	require.ErrorIs(t, err, ErrFieldLengthExceeded)
}
