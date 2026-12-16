package moqtransport

import (
	"errors"
	"fmt"
	"time"
)

// ErrRequestClosed is returned when a request stream ends before the peer
// answered the request.
var ErrRequestClosed = errors.New("request stream closed without response")

// ErrGoAwaySent is returned when GOAWAY was already sent on the same stream.
var ErrGoAwaySent = errors.New("GOAWAY already sent")

// ErrGoAwayURIFromClient is returned when a client tries to send a GOAWAY
// with a new session URI.
var ErrGoAwayURIFromClient = errors.New("only servers may send a new session URI")

// Redirect carries the target of a REQUEST_ERROR with code REDIRECT.
type Redirect struct {
	ConnectURI string
	Namespace  [][]byte
	Name       []byte
}

// RequestError is a REQUEST_ERROR received from the peer.
type RequestError struct {
	Code          RequestErrorCode
	Reason        string
	RetryInterval uint64
	Redirect      *Redirect
	// UnsupportedProperties lists unsupported mandatory property types.
	UnsupportedProperties []uint64
}

func (e *RequestError) Error() string {
	return fmt.Sprintf("request error %#x: %s", uint64(e.Code), e.Reason)
}

func (e *RequestError) Is(target error) bool {
	other, ok := target.(*RequestError)
	return ok && e.Code == other.Code
}

// RetryAfter returns the interval after which the request may be retried.
// The second return value is false when the peer asked not to retry.
func (e *RequestError) RetryAfter() (time.Duration, bool) {
	if e.RetryInterval == 0 {
		return 0, false
	}
	return time.Duration(e.RetryInterval-1) * time.Millisecond, true
}

// PublishDone is returned by ReadObject once the publisher ended the
// subscription with PUBLISH_DONE.
type PublishDone struct {
	StatusCode  PublishDoneStatusCode
	Reason      string
	StreamCount uint64
}

// PublishDoneUnknownStreamCount indicates that the publisher could not
// determine the exact number of data streams it opened.
const PublishDoneUnknownStreamCount = ^uint64(0)

func (e *PublishDone) Error() string {
	return fmt.Sprintf("publish done %#x: %s", uint64(e.StatusCode), e.Reason)
}

func (e *PublishDone) Is(target error) bool {
	other, ok := target.(*PublishDone)
	return ok && e.StatusCode == other.StatusCode
}

// ErrorCode is a session termination error code.
type ErrorCode uint64

const (
	ErrorCodeNoError                 ErrorCode = 0x00
	ErrorCodeInternal                ErrorCode = 0x01
	ErrorCodeUnauthorized            ErrorCode = 0x02
	ErrorCodeProtocolViolation       ErrorCode = 0x03
	ErrorCodeInvalidRequestID        ErrorCode = 0x04
	ErrorCodeDuplicateTrackAlias     ErrorCode = 0x05
	ErrorCodeMalformedKeyValue       ErrorCode = 0x06
	ErrorCodeInvalidPath             ErrorCode = 0x08
	ErrorCodeMalformedPath           ErrorCode = 0x09
	ErrorCodeGoAwayTimeout           ErrorCode = 0x10
	ErrorCodeControlMessageTimeout   ErrorCode = 0x11
	ErrorCodeDataStreamTimeout       ErrorCode = 0x12
	ErrorCodeAuthTokenCacheOverflow  ErrorCode = 0x13
	ErrorCodeDuplicateAuthTokenAlias ErrorCode = 0x14
	ErrorCodeMalformedAuthToken      ErrorCode = 0x16
	ErrorCodeUnknownAuthTokenAlias   ErrorCode = 0x17
	ErrorCodeExpiredAuthToken        ErrorCode = 0x18
	ErrorCodeInvalidAuthority        ErrorCode = 0x19
	ErrorCodeMalformedAuthority      ErrorCode = 0x1A
	ErrorCodeTooManyRequestUpdates   ErrorCode = 0x1B
	ErrorCodeInvalidStreamHeader     ErrorCode = 0x200
	ErrorCodeMalformedObject         ErrorCode = 0x201
	ErrorCodeInvalidObjectStatus     ErrorCode = 0x202
	ErrorCodeTruncatedObject         ErrorCode = 0x203
	ErrorCodeMalformedMessage        ErrorCode = 0x300
	ErrorCodeInvalidField            ErrorCode = 0x301
	ErrorCodeInvalidTrackNamespace   ErrorCode = 0x302
	ErrorCodeUnexpectedMessage       ErrorCode = 0x303
	ErrorCodeRoleViolation           ErrorCode = 0x304
	ErrorCodeInvalidParameter        ErrorCode = 0x305
	ErrorCodeClosedControlStream     ErrorCode = 0x306
	ErrorCodeDeltaEncodingOverflow   ErrorCode = 0x400
	ErrorCodeFieldLengthExceeded     ErrorCode = 0x401
)

func (c ErrorCode) valid() bool {
	switch c {
	case ErrorCodeNoError,
		ErrorCodeInternal,
		ErrorCodeUnauthorized,
		ErrorCodeProtocolViolation,
		ErrorCodeInvalidRequestID,
		ErrorCodeDuplicateTrackAlias,
		ErrorCodeMalformedKeyValue,
		ErrorCodeInvalidPath,
		ErrorCodeMalformedPath,
		ErrorCodeGoAwayTimeout,
		ErrorCodeControlMessageTimeout,
		ErrorCodeDataStreamTimeout,
		ErrorCodeAuthTokenCacheOverflow,
		ErrorCodeDuplicateAuthTokenAlias,
		ErrorCodeMalformedAuthToken,
		ErrorCodeUnknownAuthTokenAlias,
		ErrorCodeExpiredAuthToken,
		ErrorCodeInvalidAuthority,
		ErrorCodeMalformedAuthority,
		ErrorCodeTooManyRequestUpdates,
		ErrorCodeInvalidStreamHeader,
		ErrorCodeMalformedObject,
		ErrorCodeInvalidObjectStatus,
		ErrorCodeTruncatedObject,
		ErrorCodeMalformedMessage,
		ErrorCodeInvalidField,
		ErrorCodeInvalidTrackNamespace,
		ErrorCodeUnexpectedMessage,
		ErrorCodeRoleViolation,
		ErrorCodeInvalidParameter,
		ErrorCodeClosedControlStream,
		ErrorCodeDeltaEncodingOverflow,
		ErrorCodeFieldLengthExceeded:
		return true
	}
	return false
}

func (c ErrorCode) normalize() ErrorCode {
	if c.valid() {
		return c
	}
	return ErrorCodeInternal
}

// RequestErrorCode is a REQUEST_ERROR error code.
type RequestErrorCode uint64

const (
	RequestErrorCodeInternal             RequestErrorCode = 0x00
	RequestErrorCodeUnauthorized         RequestErrorCode = 0x01
	RequestErrorCodeTimeout              RequestErrorCode = 0x02
	RequestErrorCodeNotSupported         RequestErrorCode = 0x03
	RequestErrorCodeMalformedAuthToken   RequestErrorCode = 0x04
	RequestErrorCodeExpiredAuthToken     RequestErrorCode = 0x05
	RequestErrorCodeGoingAway            RequestErrorCode = 0x06
	RequestErrorCodeExcessiveLoad        RequestErrorCode = 0x09
	RequestErrorCodeUnavailable          RequestErrorCode = 0x0A
	RequestErrorCodeDoesNotExist         RequestErrorCode = 0x10
	RequestErrorCodeInvalidRange         RequestErrorCode = 0x11
	RequestErrorCodeMalformedTrack       RequestErrorCode = 0x12
	RequestErrorCodeUninterested         RequestErrorCode = 0x20
	RequestErrorCodeNamespaceTooLarge    RequestErrorCode = 0x31
	RequestErrorCodeUnsupportedExtension RequestErrorCode = 0x33
	RequestErrorCodeRedirect             RequestErrorCode = 0x34
	RequestErrorCodeConflictingFilters   RequestErrorCode = 0x35
	RequestErrorCodeInvalidFilter        RequestErrorCode = 0x36
)

func (c RequestErrorCode) valid() bool {
	switch c {
	case RequestErrorCodeInternal,
		RequestErrorCodeUnauthorized,
		RequestErrorCodeTimeout,
		RequestErrorCodeNotSupported,
		RequestErrorCodeMalformedAuthToken,
		RequestErrorCodeExpiredAuthToken,
		RequestErrorCodeGoingAway,
		RequestErrorCodeExcessiveLoad,
		RequestErrorCodeUnavailable,
		RequestErrorCodeDoesNotExist,
		RequestErrorCodeInvalidRange,
		RequestErrorCodeMalformedTrack,
		RequestErrorCodeUninterested,
		RequestErrorCodeNamespaceTooLarge,
		RequestErrorCodeUnsupportedExtension,
		RequestErrorCodeRedirect,
		RequestErrorCodeConflictingFilters,
		RequestErrorCodeInvalidFilter:
		return true
	}
	return false
}

func (c RequestErrorCode) normalize() RequestErrorCode {
	if c.valid() {
		return c
	}
	return RequestErrorCodeInternal
}

// StreamResetErrorCode is used when resetting a stream or sending STOP_SENDING.
type StreamResetErrorCode uint32

const (
	StreamResetErrorCodeInternal         StreamResetErrorCode = 0x00
	StreamResetErrorCodeCancelled        StreamResetErrorCode = 0x01
	StreamResetErrorCodeDeliveryTimeout  StreamResetErrorCode = 0x02
	StreamResetErrorCodeSessionClosed    StreamResetErrorCode = 0x03
	StreamResetErrorCodeGoingAway        StreamResetErrorCode = 0x04
	StreamResetErrorCodeTooFarBehind     StreamResetErrorCode = 0x05
	StreamResetErrorCodeExpiredAuthToken StreamResetErrorCode = 0x07
	StreamResetErrorCodeExcessiveLoad    StreamResetErrorCode = 0x09
	StreamResetErrorCodeMalformedTrack   StreamResetErrorCode = 0x12
)

func (c StreamResetErrorCode) valid() bool {
	switch c {
	case StreamResetErrorCodeInternal,
		StreamResetErrorCodeCancelled,
		StreamResetErrorCodeDeliveryTimeout,
		StreamResetErrorCodeSessionClosed,
		StreamResetErrorCodeGoingAway,
		StreamResetErrorCodeTooFarBehind,
		StreamResetErrorCodeExpiredAuthToken,
		StreamResetErrorCodeExcessiveLoad,
		StreamResetErrorCodeMalformedTrack:
		return true
	}
	return false
}

func (c StreamResetErrorCode) normalize() StreamResetErrorCode {
	if c.valid() {
		return c
	}
	return StreamResetErrorCodeInternal
}

// PublishDoneStatusCode says why a subscription ended.
type PublishDoneStatusCode uint64

const (
	PublishDoneStatusCodeInternal         PublishDoneStatusCode = 0x00
	PublishDoneStatusCodeUnauthorized     PublishDoneStatusCode = 0x01
	PublishDoneStatusCodeTrackEnded       PublishDoneStatusCode = 0x02
	PublishDoneStatusCodeGoingAway        PublishDoneStatusCode = 0x04
	PublishDoneStatusCodeTooFarBehind     PublishDoneStatusCode = 0x05
	PublishDoneStatusCodeExpired          PublishDoneStatusCode = 0x06
	PublishDoneStatusCodeExpiredAuthToken PublishDoneStatusCode = 0x07
	PublishDoneStatusCodeUpdateFailed     PublishDoneStatusCode = 0x08
	PublishDoneStatusCodeExcessiveLoad    PublishDoneStatusCode = 0x09
	PublishDoneStatusCodeMalformedTrack   PublishDoneStatusCode = 0x12
)

func (c PublishDoneStatusCode) valid() bool {
	switch c {
	case PublishDoneStatusCodeInternal,
		PublishDoneStatusCodeUnauthorized,
		PublishDoneStatusCodeTrackEnded,
		PublishDoneStatusCodeGoingAway,
		PublishDoneStatusCodeTooFarBehind,
		PublishDoneStatusCodeExpired,
		PublishDoneStatusCodeExpiredAuthToken,
		PublishDoneStatusCodeUpdateFailed,
		PublishDoneStatusCodeExcessiveLoad,
		PublishDoneStatusCodeMalformedTrack:
		return true
	}
	return false
}

func (c PublishDoneStatusCode) normalize() PublishDoneStatusCode {
	if c.valid() {
		return c
	}
	return PublishDoneStatusCodeInternal
}
