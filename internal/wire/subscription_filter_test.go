package wire

import (
	"math"
	"testing"

	"github.com/mengelbart/moqtransport/varint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscriptionFilterRoundTrip(t *testing.T) {
	for _, f := range []SubscriptionFilter{
		{FilterType: FilterTypeNextGroupStart},
		{FilterType: FilterTypeLargestObject},
		{FilterType: FilterTypeAbsoluteStart, Start: Location{Group: 3, Object: 9}},
		{FilterType: FilterTypeAbsoluteRange, Start: Location{Group: 3, Object: 9}, EndGroupDelta: 400},
	} {
		got, err := ParseSubscriptionFilter(f.Append(nil))
		require.NoError(t, err)
		assert.Equal(t, f, got)
	}
}

func TestSubscriptionFilterEncoding(t *testing.T) {
	f := SubscriptionFilter{FilterType: FilterTypeAbsoluteRange, Start: Location{Group: 1, Object: 2}, EndGroupDelta: 3}
	assert.Equal(t, []byte{0x04, 0x01, 0x02, 0x03}, f.Append(nil))
	f = SubscriptionFilter{FilterType: FilterTypeLargestObject, Start: Location{Group: 1}}
	assert.Equal(t, []byte{0x02}, f.Append(nil))
}

func TestParseSubscriptionFilterErrors(t *testing.T) {
	overflow := []byte{0x04}
	overflow = varint.Append(overflow, math.MaxUint64-2)
	overflow = append(overflow, 0x00)
	overflow = varint.Append(overflow, 3)

	cases := map[string]struct {
		data []byte
		err  error
	}{
		"unknown type":   {[]byte{0x05}, ErrUnknownFilterType},
		"zero type":      {[]byte{0x00}, ErrUnknownFilterType},
		"trailing bytes": {[]byte{0x02, 0x00}, ErrFilterTrailing},
		"overflow":       {overflow, ErrFilterEndOverflow},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseSubscriptionFilter(tc.data)
			assert.ErrorIs(t, err, tc.err)
		})
	}

	full := (&SubscriptionFilter{FilterType: FilterTypeAbsoluteRange, Start: Location{Group: 1, Object: 2}, EndGroupDelta: 3}).Append(nil)
	for i := range len(full) {
		_, err := ParseSubscriptionFilter(full[:i])
		assert.Error(t, err, "truncated to %v bytes", i)
	}
}
