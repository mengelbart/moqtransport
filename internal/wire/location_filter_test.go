package wire

import (
	"math"
	"testing"

	"github.com/mengelbart/moqtransport/varint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocationFilterEncoding(t *testing.T) {
	tests := []struct {
		filter LocationFilter
		wire   []byte
	}{
		{LocationFilter{FilterType: FilterTypeNone}, []byte{0}},
		{LocationFilter{FilterType: FilterTypeRelativeStart, Start: Location{Group: 3}}, []byte{1, 3}},
		{LocationFilter{FilterType: FilterTypeAbsoluteStart, Start: Location{Group: 3, Object: 9}}, []byte{2, 3, 9}},
		{LocationFilter{FilterType: FilterTypeAbsoluteGroupEnd, Start: Location{Group: 3, Object: 9}, EndGroupDelta: 4}, []byte{3, 3, 9, 4}},
		{LocationFilter{FilterType: FilterTypeAbsoluteRange, Start: Location{Group: 3, Object: 9}, EndGroupDelta: 4, EndObject: 5}, []byte{4, 3, 9, 4, 5}},
		{LocationFilter{FilterType: FilterTypeNextObject}, []byte{5}},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.wire, tc.filter.Append(nil))
		got, err := ParseLocationFilter(tc.wire)
		require.NoError(t, err)
		assert.Equal(t, tc.filter, got)
	}
}

func TestLocationFilterErrors(t *testing.T) {
	overflow := varint.Append([]byte{3}, math.MaxUint64)
	overflow = append(overflow, 0, 1)
	for _, tc := range []struct {
		data []byte
		err  error
	}{
		{[]byte{6}, ErrUnknownFilterType},
		{[]byte{0, 0}, ErrFilterTrailing},
		{overflow, ErrFilterEndOverflow},
	} {
		_, err := ParseLocationFilter(tc.data)
		assert.ErrorIs(t, err, tc.err)
	}
	for _, b := range [][]byte{{1}, {2, 0}, {3, 0, 0}, {4, 0, 0, 0}} {
		_, err := ParseLocationFilter(b)
		assert.Error(t, err)
	}
}
