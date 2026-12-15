package wire

import (
	"bytes"
	"errors"
	"fmt"
	"math"

	"github.com/mengelbart/moqtransport/varint"
)

var ErrInvalidRangeFilter = errors.New("invalid range filter")

// FilterRange is inclusive. A nil End makes the last range open-ended.
type FilterRange struct {
	Start uint64
	End   *uint64
}

// RangeFilter is the contents of a length-prefixed range-filter parameter.
// Remove represents the zero-length form.
type RangeFilter struct {
	Remove       bool
	SetID        uint8
	PropertyType uint64
	Ranges       []FilterRange
}

// Append encodes the value without its length prefix. property selects a
// property filter, which includes a Property Type.
func (f RangeFilter) Append(buf []byte, property bool) ([]byte, error) {
	if f.Remove {
		return buf, nil
	}
	buf = append(buf, f.SetID)
	if property {
		buf = varint.Append(buf, f.PropertyType)
	}
	var previous uint64
	for i, r := range f.Ranges {
		if r.Start < previous {
			return nil, fmt.Errorf("%w: start before previous end", ErrInvalidRangeFilter)
		}
		buf = varint.Append(buf, r.Start-previous)
		if r.End == nil {
			if i != len(f.Ranges)-1 {
				return nil, fmt.Errorf("%w: open-ended range is not last", ErrInvalidRangeFilter)
			}
			break
		}
		if *r.End < r.Start {
			return nil, fmt.Errorf("%w: end before start", ErrInvalidRangeFilter)
		}
		buf = varint.Append(buf, *r.End-r.Start)
		previous = *r.End
	}
	return buf, nil
}

func ParseRangeFilter(data []byte, property bool) (RangeFilter, error) {
	if len(data) == 0 {
		return RangeFilter{Remove: true}, nil
	}
	r := &boundedReader{reader: bytes.NewReader(data), n: int64(len(data))}
	setID, err := r.ReadByte()
	if err != nil {
		return RangeFilter{}, err
	}
	f := RangeFilter{SetID: setID}
	if property {
		if f.PropertyType, err = varint.Read(r); err != nil {
			return f, err
		}
	}
	var previous uint64
	for r.remaining() > 0 {
		delta, err := varint.Read(r)
		if err != nil {
			return f, err
		}
		if delta > math.MaxUint64-previous {
			return f, fmt.Errorf("%w: start overflow", ErrInvalidRangeFilter)
		}
		entry := FilterRange{Start: previous + delta}
		if r.remaining() > 0 {
			delta, err = varint.Read(r)
			if err != nil {
				return f, err
			}
			if delta > math.MaxUint64-entry.Start {
				return f, fmt.Errorf("%w: end overflow", ErrInvalidRangeFilter)
			}
			end := entry.Start + delta
			entry.End = &end
			previous = end
		}
		f.Ranges = append(f.Ranges, entry)
	}
	return f, nil
}
