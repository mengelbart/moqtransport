package wire

import (
	"bytes"
	"fmt"
)

const maxReasonPhraseLength = 1024

// RedirectDetail encodes a redirect as a REQUEST_ERROR detail.
func RedirectDetail(redirect Redirect) KeyValuePair {
	return KeyValuePair{Type: RequestErrorDetailRedirect, Bytes: redirect.append_v23(nil)}
}

// ParseRedirectDetail decodes the value of a REDIRECT detail.
func ParseRedirectDetail(detail KeyValuePair) (Redirect, error) {
	var redirect Redirect
	r := &boundedReader{reader: bytes.NewReader(detail.Bytes), n: int64(len(detail.Bytes))}
	if err := redirect.parse_v23(r); err != nil {
		return Redirect{}, fmt.Errorf("invalid redirect detail: %w", err)
	}
	if r.remaining() != 0 {
		return Redirect{}, fmt.Errorf("invalid redirect detail: %w", ErrLengthMismatch)
	}
	return redirect, nil
}
