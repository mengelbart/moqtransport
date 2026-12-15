package wire

import (
	"math"
	"testing"

	"github.com/mengelbart/moqtransport/varint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRangeFilterEncoding(t *testing.T) {
	end1, end2 := uint64(5), uint64(15)
	f := RangeFilter{SetID: 7, PropertyType: 8, Ranges: []FilterRange{
		{Start: 3, End: &end1}, {Start: 10, End: &end2}, {Start: 17},
	}}
	b, err := f.Append(nil, true)
	require.NoError(t, err)
	assert.Equal(t, []byte{7, 8, 3, 2, 5, 5, 2}, b)
	got, err := ParseRangeFilter(b, true)
	require.NoError(t, err)
	assert.Equal(t, f, got)

	b, err = (RangeFilter{Remove: true}).Append(nil, false)
	require.NoError(t, err)
	assert.Empty(t, b)
	got, err = ParseRangeFilter(b, false)
	require.NoError(t, err)
	assert.True(t, got.Remove)
}

func TestRangeFilterInvalid(t *testing.T) {
	overflow := varint.Append([]byte{0}, math.MaxUint64)
	overflow = append(overflow, 1)
	_, err := ParseRangeFilter(overflow, false)
	assert.ErrorIs(t, err, ErrInvalidRangeFilter)
	_, err = ParseRangeFilter([]byte{1}, true)
	assert.Error(t, err)
	_, err = (RangeFilter{Ranges: []FilterRange{{Start: 1}, {Start: 2}}}).Append(nil, false)
	assert.ErrorIs(t, err, ErrInvalidRangeFilter)
	end := uint64(1)
	_, err = (RangeFilter{Ranges: []FilterRange{{Start: 2, End: &end}}}).Append(nil, false)
	assert.ErrorIs(t, err, ErrInvalidRangeFilter)
}
