package moqtransport

import (
	"fmt"
	"testing"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionParseErrorFetchObject(t *testing.T) {
	cases := map[error]ErrorCode{
		wire.ErrInvalidTrackNamespace: ErrorCodeInvalidTrackNamespace,
		wire.ErrEmptyTrackName:        ErrorCodeProtocolViolation,
		wire.ErrMalformedKeyValue:     ErrorCodeMalformedKeyValue,
		wire.ErrMalformedObject:       ErrorCodeMalformedObject,
		wire.ErrDeltaEncodingOverflow: ErrorCodeDeltaEncodingOverflow,
	}
	for err, code := range cases {
		se, ok := sessionParseError(fmt.Errorf("wrapped: %w", err))
		require.True(t, ok)
		assert.Equal(t, uint64(code), se.Code)
	}
}
