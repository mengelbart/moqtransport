package moqtransport

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestErrorCodeNormalize(t *testing.T) {
	assert.Equal(t, ErrorCodeNoError, ErrorCodeNoError.normalize())
	assert.Equal(t, ErrorCodeMalformedKeyValue, ErrorCodeMalformedKeyValue.normalize())
	assert.Equal(t, ErrorCodeFieldLengthExceeded, ErrorCodeFieldLengthExceeded.normalize())
	assert.Equal(t, ErrorCodeInternal, ErrorCode(0x15).normalize())
	assert.Equal(t, ErrorCodeInternal, ErrorCode(0x999).normalize())
}

func TestRequestErrorCodeNormalize(t *testing.T) {
	assert.Equal(t, RequestErrorCodeUnavailable, RequestErrorCodeUnavailable.normalize())
	assert.Equal(t, RequestErrorCodeConflictingFilters, RequestErrorCodeConflictingFilters.normalize())
	assert.Equal(t, RequestErrorCodeInvalidFilter, RequestErrorCodeInvalidFilter.normalize())
	assert.Equal(t, RequestErrorCodeInternal, RequestErrorCode(0x19).normalize())
	assert.Equal(t, RequestErrorCodeInternal, RequestErrorCode(0x30).normalize())
	assert.Equal(t, RequestErrorCodeInternal, RequestErrorCode(0x32).normalize())
	assert.Equal(t, RequestErrorCodeInternal, RequestErrorCode(0x999).normalize())
}

func TestStreamResetErrorCodeNormalize(t *testing.T) {
	assert.Equal(t, StreamResetErrorCodeCancelled, StreamResetErrorCodeCancelled.normalize())
	assert.Equal(t, StreamResetErrorCodeMalformedTrack, StreamResetErrorCodeMalformedTrack.normalize())
	assert.Equal(t, StreamResetErrorCodeInternal, StreamResetErrorCode(0x06).normalize())
	assert.Equal(t, StreamResetErrorCodeInternal, StreamResetErrorCode(0x999).normalize())
}

func TestPublishDoneStatusCodeNormalize(t *testing.T) {
	assert.Equal(t, PublishDoneStatusCodeExpiredAuthToken, PublishDoneStatusCodeExpiredAuthToken.normalize())
	assert.Equal(t, PublishDoneStatusCodeTrackEnded, PublishDoneStatusCodeTrackEnded.normalize())
	assert.Equal(t, PublishDoneStatusCodeInternal, PublishDoneStatusCode(0x03).normalize())
	assert.Equal(t, PublishDoneStatusCodeInternal, PublishDoneStatusCode(0x999).normalize())
}
