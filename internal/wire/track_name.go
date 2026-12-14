package wire

import (
	"errors"
	"fmt"

	"github.com/mengelbart/moqtransport/varint"
)

const (
	maxTrackNamespaceFields = 32
	maxFullTrackNameLength  = 4096
)

var (
	ErrInvalidTrackNamespace = errors.New("invalid track namespace")
	ErrEmptyTrackName        = errors.New("empty track name")
)

func readTrackNamespace(r messageReader) ([][]byte, error) {
	count, err := varint.Read(r)
	if err != nil {
		return nil, err
	}
	if count > maxTrackNamespaceFields {
		return nil, fmt.Errorf("%w: %d fields", ErrInvalidTrackNamespace, count)
	}

	fields := make([][]byte, 0, count)
	var length uint64
	for range count {
		n, err := varint.Read(r)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, fmt.Errorf("%w: empty field", ErrInvalidTrackNamespace)
		}
		if n > maxFullTrackNameLength-length {
			return nil, fmt.Errorf("%w: track namespace", ErrFieldLengthExceeded)
		}
		length += n
		field, err := readBytes(r, n)
		if err != nil {
			return nil, err
		}
		fields = append(fields, field)
	}
	return fields, nil
}

func readTrackName(r messageReader, namespace [][]byte, allowEmpty bool) ([]byte, error) {
	length, err := varint.Read(r)
	if err != nil {
		return nil, err
	}
	if length == 0 && !allowEmpty {
		return nil, ErrEmptyTrackName
	}
	var namespaceLength uint64
	for _, field := range namespace {
		namespaceLength += uint64(len(field))
	}
	if length > maxFullTrackNameLength-namespaceLength {
		return nil, fmt.Errorf("%w: full track name", ErrFieldLengthExceeded)
	}
	return readBytes(r, length)
}
