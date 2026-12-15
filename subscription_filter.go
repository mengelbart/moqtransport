package moqtransport

import (
	"errors"
	"fmt"
	"math"

	"github.com/mengelbart/moqtransport/internal/wire"
)

var (
	// ErrOutsideFilter is returned when a publisher tries to send an object
	// that does not pass the subscription filter.
	ErrOutsideFilter = errors.New("object outside of the subscription filter")

	// ErrInvalidRange is retained for compatibility. Subscription filters
	// ending before the largest object are valid in draft-23.
	// Deprecated: Accept no longer returns this error.
	ErrInvalidRange = errors.New("subscription filter end group already published")

	errInvalidFilter = errors.New("invalid subscription filter")
)

// FilterType selects how a SubscriptionFilter determines its start location.
type FilterType uint64

const (
	FilterTypeNone             FilterType = FilterType(wire.FilterTypeNone)
	FilterTypeRelativeStart    FilterType = FilterType(wire.FilterTypeRelativeStart)
	FilterTypeAbsoluteStart    FilterType = FilterType(wire.FilterTypeAbsoluteStart)
	FilterTypeAbsoluteGroupEnd FilterType = FilterType(wire.FilterTypeAbsoluteGroupEnd)
	FilterTypeAbsoluteRange    FilterType = FilterType(wire.FilterTypeAbsoluteRange)
	FilterTypeNextObject       FilterType = FilterType(wire.FilterTypeNextObject)
	FilterTypeNextGroupStart              = FilterTypeRelativeStart
	FilterTypeLargestObject               = FilterTypeNextObject
)

// A SubscriptionFilter limits the objects a subscription delivers. Start.Group
// is a count back from the next group for a relative filter and an absolute
// location otherwise. EndGroup bounds both range forms; EndObject additionally
// bounds FilterTypeAbsoluteRange.
type SubscriptionFilter struct {
	Type      FilterType
	Start     Location
	EndGroup  uint64
	EndObject uint64
}

// NextGroupStartFilter starts the subscription at the beginning of the group
// after the largest object.
func NextGroupStartFilter() SubscriptionFilter {
	return RelativeStartFilter(0)
}

// RelativeStartFilter counts groups backwards from the next group.
func RelativeStartFilter(groups uint64) SubscriptionFilter {
	return SubscriptionFilter{Type: FilterTypeRelativeStart, Start: Location{Group: groups}}
}

// LargestObjectFilter starts the subscription right after the largest object.
func LargestObjectFilter() SubscriptionFilter {
	return SubscriptionFilter{Type: FilterTypeLargestObject}
}

// AbsoluteStartFilter starts the subscription at start.
func AbsoluteStartFilter(start Location) SubscriptionFilter {
	return SubscriptionFilter{Type: FilterTypeAbsoluteStart, Start: start}
}

// AbsoluteRangeFilter delivers the objects from start up to the end of
// endGroup.
func AbsoluteRangeFilter(start Location, endGroup uint64) SubscriptionFilter {
	return SubscriptionFilter{Type: FilterTypeAbsoluteGroupEnd, Start: start, EndGroup: endGroup}
}

// AbsoluteObjectRangeFilter includes locations from start through end.
func AbsoluteObjectRangeFilter(start, end Location) SubscriptionFilter {
	return SubscriptionFilter{Type: FilterTypeAbsoluteRange, Start: start, EndGroup: end.Group, EndObject: end.Object}
}

func (f SubscriptionFilter) toWire() (wire.LocationFilter, error) {
	w := wire.LocationFilter{FilterType: uint64(f.Type)}
	switch f.Type {
	case FilterTypeNone, FilterTypeNextObject:
	case FilterTypeRelativeStart:
		w.Start.Group = f.Start.Group
	case FilterTypeAbsoluteStart:
		w.Start = wire.Location{Group: f.Start.Group, Object: f.Start.Object}
	case FilterTypeAbsoluteGroupEnd, FilterTypeAbsoluteRange:
		if f.EndGroup < f.Start.Group {
			return w, fmt.Errorf("%w: end group %d before start group %d", errInvalidFilter, f.EndGroup, f.Start.Group)
		}
		if f.Type == FilterTypeAbsoluteRange && f.EndGroup == f.Start.Group && f.EndObject < f.Start.Object {
			return w, fmt.Errorf("%w: end object before start object", errInvalidFilter)
		}
		w.Start = wire.Location{Group: f.Start.Group, Object: f.Start.Object}
		w.EndGroupDelta = f.EndGroup - f.Start.Group
		w.EndObject = f.EndObject
	default:
		return w, fmt.Errorf("%w: unknown type %d", errInvalidFilter, f.Type)
	}
	return w, nil
}

func filterFromWire(w wire.LocationFilter) SubscriptionFilter {
	f := SubscriptionFilter{
		Type:  FilterType(w.FilterType),
		Start: Location{Group: w.Start.Group, Object: w.Start.Object},
	}
	if f.Type == FilterTypeAbsoluteGroupEnd || f.Type == FilterTypeAbsoluteRange {
		f.EndGroup = w.Start.Group + w.EndGroupDelta
	}
	f.EndObject = w.EndObject
	return f
}

// WithSubscriptionFilter limits the objects the publisher sends for the
// subscription. Without it, the subscription is unfiltered.
func WithSubscriptionFilter(f SubscriptionFilter) OutgoingSubscribeRequestOption {
	return func(r *OutgoingSubscribeRequest) error {
		w, err := f.toWire()
		if err != nil {
			return err
		}
		r.parameters = setParameter(r.parameters, wire.Parameter{
			Type:  wire.ParameterTypeLocationFilter,
			Bytes: w.Append(nil),
		})
		return nil
	}
}

// deliveryRange is the range of locations a publisher may send for a
// subscription, resolved from its filter when it is accepted.
type deliveryRange struct {
	start         Location
	endGroup      uint64
	bounded       bool
	endObject     uint64
	objectBounded bool
	empty         bool
}

// resolveFilter computes the delivery range of filter, which is nil for an
// unfiltered subscription. largest is the largest object announced in
// SUBSCRIBE_OK, or nil if nothing was published yet.
func resolveFilter(filter *SubscriptionFilter, largest *Location) deliveryRange {
	if filter == nil {
		return deliveryRange{}
	}
	switch filter.Type {
	case FilterTypeNone:
		return deliveryRange{}
	case FilterTypeNextObject:
		if largest == nil {
			return deliveryRange{}
		}
		if largest.Object == math.MaxUint64 {
			if largest.Group == math.MaxUint64 {
				return deliveryRange{empty: true}
			}
			return deliveryRange{start: Location{Group: largest.Group + 1}}
		}
		return deliveryRange{start: Location{Group: largest.Group, Object: largest.Object + 1}}
	case FilterTypeRelativeStart:
		if largest == nil {
			return deliveryRange{}
		}
		groups := filter.Start.Group
		if groups == 0 {
			if largest.Group == math.MaxUint64 {
				return deliveryRange{start: Location{Group: math.MaxUint64}}
			}
			return deliveryRange{start: Location{Group: largest.Group + 1}}
		}
		if groups-1 > largest.Group {
			return deliveryRange{}
		}
		return deliveryRange{start: Location{Group: largest.Group - (groups - 1)}}
	case FilterTypeAbsoluteGroupEnd:
		return deliveryRange{start: filter.Start, endGroup: filter.EndGroup, bounded: true}
	case FilterTypeAbsoluteRange:
		return deliveryRange{start: filter.Start, endGroup: filter.EndGroup, bounded: true, endObject: filter.EndObject, objectBounded: true}
	}
	return deliveryRange{start: filter.Start}
}

func (d deliveryRange) containsGroup(group uint64) bool {
	return !d.empty && group >= d.start.Group && (!d.bounded || group <= d.endGroup)
}

func (d deliveryRange) contains(l Location) bool {
	return d.containsGroup(l.Group) && l.Compare(d.start) >= 0 &&
		(!d.objectBounded || l.Group != d.endGroup || l.Object <= d.endObject)
}

// minObjectID returns the smallest object ID of group that passes the filter.
func (d deliveryRange) minObjectID(group uint64) uint64 {
	if group == d.start.Group {
		return d.start.Object
	}
	return 0
}
