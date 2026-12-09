package wire

import (
	"bytes"
	"errors"
	"fmt"
	"math"

	"github.com/mengelbart/moqtransport/varint"
)

const (
	FilterTypeNextGroupStart uint64 = 0x1
	FilterTypeLargestObject  uint64 = 0x2
	FilterTypeAbsoluteStart  uint64 = 0x3
	FilterTypeAbsoluteRange  uint64 = 0x4
)

// Subscription filter errors, all close the session with PROTOCOL_VIOLATION.
var (
	ErrUnknownFilterType = errors.New("unknown subscription filter type")
	ErrFilterEndOverflow = errors.New("subscription filter end group exceeds 2^64-1")
	ErrFilterTrailing    = errors.New("trailing bytes after subscription filter")
)

// SubscriptionFilter is the value of the SUBSCRIPTION_FILTER parameter. Start
// is used by AbsoluteStart and AbsoluteRange, EndGroupDelta by AbsoluteRange.
type SubscriptionFilter struct {
	FilterType    uint64
	Start         Location
	EndGroupDelta uint64
}

func (f *SubscriptionFilter) Append(buf []byte) []byte {
	buf = varint.Append(buf, f.FilterType)
	if f.FilterType == FilterTypeAbsoluteStart || f.FilterType == FilterTypeAbsoluteRange {
		buf = f.Start.append_v23(buf)
	}
	if f.FilterType == FilterTypeAbsoluteRange {
		buf = varint.Append(buf, f.EndGroupDelta)
	}
	return buf
}

// ParseSubscriptionFilter reads a filter that must span all of data.
func ParseSubscriptionFilter(data []byte) (SubscriptionFilter, error) {
	r := &boundedReader{reader: bytes.NewReader(data), n: int64(len(data))}
	var f SubscriptionFilter
	var err error
	f.FilterType, err = varint.Read(r)
	if err != nil {
		return f, err
	}
	switch f.FilterType {
	case FilterTypeNextGroupStart, FilterTypeLargestObject:
	case FilterTypeAbsoluteStart:
		if err := f.Start.parse_v23(r); err != nil {
			return f, err
		}
	case FilterTypeAbsoluteRange:
		if err := f.Start.parse_v23(r); err != nil {
			return f, err
		}
		if f.EndGroupDelta, err = varint.Read(r); err != nil {
			return f, err
		}
		if f.EndGroupDelta > math.MaxUint64-f.Start.Group {
			return f, ErrFilterEndOverflow
		}
	default:
		return f, fmt.Errorf("%w: %d", ErrUnknownFilterType, f.FilterType)
	}
	if r.remaining() != 0 {
		return f, ErrFilterTrailing
	}
	return f, nil
}
