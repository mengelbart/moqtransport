package wire

import (
	"errors"
	"fmt"

	"github.com/mengelbart/moqtransport/varint"
)

const (
	SetupOptionTypePath                  uint64 = 0x01
	SetupOptionTypeAuthorizationToken    uint64 = 0x03
	SetupOptionTypeMaxAuthTokenCacheSize uint64 = 0x04
	SetupOptionTypeAuthority             uint64 = 0x05
	SetupOptionTypeMaxFilterRanges       uint64 = 0x06
	SetupOptionTypeMoqtImplementation    uint64 = 0x07
	SetupOptionTypeMaxRequestUpdates     uint64 = 0x08
	SetupOptionTypeMaxControlMessageSize uint64 = 0x09
)

const DefaultMaxControlMessageSize uint64 = 65535

var setupOptionNames = map[uint64]string{
	SetupOptionTypePath:                  "PATH",
	SetupOptionTypeAuthorizationToken:    "AUTHORIZATION_TOKEN",
	SetupOptionTypeMaxAuthTokenCacheSize: "MAX_AUTH_TOKEN_CACHE_SIZE",
	SetupOptionTypeAuthority:             "AUTHORITY",
	SetupOptionTypeMaxFilterRanges:       "MAX_FILTER_RANGES",
	SetupOptionTypeMoqtImplementation:    "MOQT_IMPLEMENTATION",
	SetupOptionTypeMaxRequestUpdates:     "MAX_REQUEST_UPDATES",
	SetupOptionTypeMaxControlMessageSize: "MAX_CONTROL_MESSAGE_SIZE",
}

var repeatableSetupOptions = map[uint64]bool{
	SetupOptionTypeAuthorizationToken: true,
}

var (
	ErrDuplicateOption              = errors.New("duplicate option")
	ErrInvalidMaxControlMessageSize = errors.New("max control message size below minimum")
)

func (m *Setup) validate() error {
	if err := ValidateSetupOptions(m.Options); err != nil {
		return err
	}
	_, err := decodeMaxControlMessageSize(m.Options)
	return err
}

func ValidateSetupOptions(options []KeyValuePair) error {
	seen := make(map[uint64]struct{}, len(options))
	for _, o := range options {
		name, known := setupOptionNames[o.Type]
		if !known || repeatableSetupOptions[o.Type] {
			continue
		}
		if _, dup := seen[o.Type]; dup {
			return fmt.Errorf("%w: setup option %s", ErrDuplicateOption, name)
		}
		seen[o.Type] = struct{}{}
	}
	return nil
}

func findSetupOption(options []KeyValuePair, t uint64) (*KeyValuePair, bool) {
	for i := range options {
		if options[i].Type == t {
			return &options[i], true
		}
	}
	return nil, false
}

// BytesSetupOption returns the first option of type t and whether it was present.
func BytesSetupOption(options []KeyValuePair, t uint64) ([]byte, bool) {
	if o, ok := findSetupOption(options, t); ok {
		return o.Bytes, true
	}
	return nil, false
}

// AllBytesSetupOptions returns the values of every option of type t in order.
func AllBytesSetupOptions(options []KeyValuePair, t uint64) [][]byte {
	var values [][]byte
	for i := range options {
		if options[i].Type == t {
			values = append(values, options[i].Bytes)
		}
	}
	return values
}

// VarintSetupOption returns the first option of type t, or def when absent.
func VarintSetupOption(options []KeyValuePair, t uint64, def uint64) uint64 {
	if o, ok := findSetupOption(options, t); ok {
		return o.Varint
	}
	return def
}

// MaxControlMessageSizeOption builds a MAX_CONTROL_MESSAGE_SIZE setup option.
func MaxControlMessageSizeOption(size uint64) KeyValuePair {
	return KeyValuePair{
		Type:  SetupOptionTypeMaxControlMessageSize,
		Bytes: varint.Append(nil, size),
	}
}

// ParseMaxControlMessageSize extracts MAX_CONTROL_MESSAGE_SIZE from options,
// returning DefaultMaxControlMessageSize when absent.
func ParseMaxControlMessageSize(options []KeyValuePair) (uint64, error) {
	v, err := decodeMaxControlMessageSize(options)
	if err != nil {
		return 0, err
	}
	if v < DefaultMaxControlMessageSize {
		return 0, fmt.Errorf("%w: %d < %d", ErrInvalidMaxControlMessageSize, v, DefaultMaxControlMessageSize)
	}
	return v, nil
}

func decodeMaxControlMessageSize(options []KeyValuePair) (uint64, error) {
	b, ok := BytesSetupOption(options, SetupOptionTypeMaxControlMessageSize)
	if !ok {
		return DefaultMaxControlMessageSize, nil
	}
	v, n, err := varint.Parse(b)
	if err != nil || n != len(b) {
		return 0, fmt.Errorf("%w: MAX_CONTROL_MESSAGE_SIZE", ErrMalformedKeyValue)
	}
	return v, nil
}
