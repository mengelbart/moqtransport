package wire

import (
	"bytes"
	"errors"
	"fmt"
	"math"

	"github.com/mengelbart/moqtransport/varint"
)

const (
	FilterTypeNone             uint64 = 0x00
	FilterTypeRelativeStart    uint64 = 0x01
	FilterTypeAbsoluteStart    uint64 = 0x02
	FilterTypeAbsoluteGroupEnd uint64 = 0x03
	FilterTypeAbsoluteRange    uint64 = 0x04
	FilterTypeNextObject       uint64 = 0x05
)

var (
	ErrUnknownFilterType = errors.New("unknown location filter type")
	ErrFilterEndOverflow = errors.New("location filter end group exceeds 2^64-1")
	ErrFilterTrailing    = errors.New("trailing bytes after location filter")
)

type LocationFilter struct {
	FilterType    uint64
	Start         Location
	EndGroupDelta uint64
	EndObject     uint64
}

func (f LocationFilter) Append(buf []byte) []byte {
	buf = varint.Append(buf, f.FilterType)
	switch f.FilterType {
	case FilterTypeRelativeStart:
		buf = varint.Append(buf, f.Start.Group)
	case FilterTypeAbsoluteStart, FilterTypeAbsoluteGroupEnd, FilterTypeAbsoluteRange:
		buf = f.Start.append_v23(buf)
		if f.FilterType != FilterTypeAbsoluteStart {
			buf = varint.Append(buf, f.EndGroupDelta)
		}
		if f.FilterType == FilterTypeAbsoluteRange {
			buf = varint.Append(buf, f.EndObject)
		}
	}
	return buf
}

func parseLocationFilter(r messageReader) (LocationFilter, error) {
	var f LocationFilter
	var err error
	if f.FilterType, err = varint.Read(r); err != nil {
		return f, err
	}
	switch f.FilterType {
	case FilterTypeNone, FilterTypeNextObject:
	case FilterTypeRelativeStart:
		f.Start.Group, err = varint.Read(r)
	case FilterTypeAbsoluteStart, FilterTypeAbsoluteGroupEnd, FilterTypeAbsoluteRange:
		if err = f.Start.parse_v23(r); err != nil {
			return f, err
		}
		if f.FilterType != FilterTypeAbsoluteStart {
			if f.EndGroupDelta, err = varint.Read(r); err != nil {
				return f, err
			}
			if f.EndGroupDelta > math.MaxUint64-f.Start.Group {
				return f, ErrFilterEndOverflow
			}
		}
		if f.FilterType == FilterTypeAbsoluteRange {
			f.EndObject, err = varint.Read(r)
		}
	default:
		return f, fmt.Errorf("%w: %d", ErrUnknownFilterType, f.FilterType)
	}
	return f, err
}

func ParseLocationFilter(data []byte) (LocationFilter, error) {
	r := &boundedReader{reader: bytes.NewReader(data), n: int64(len(data))}
	f, err := parseLocationFilter(r)
	if err != nil {
		return f, err
	}
	if r.remaining() != 0 {
		return f, ErrFilterTrailing
	}
	return f, nil
}
