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

	// ErrInvalidRange is returned by Accept when the end group of the
	// subscription filter was already published. The request is rejected
	// with INVALID_RANGE.
	ErrInvalidRange = errors.New("subscription filter end group already published")

	errInvalidFilter = errors.New("invalid subscription filter")
)

// FilterType selects how a SubscriptionFilter determines its start location.
type FilterType uint64

const (
	FilterTypeNextGroupStart FilterType = FilterType(wire.FilterTypeNextGroupStart)
	FilterTypeLargestObject  FilterType = FilterType(wire.FilterTypeLargestObject)
	FilterTypeAbsoluteStart  FilterType = FilterType(wire.FilterTypeAbsoluteStart)
	FilterTypeAbsoluteRange  FilterType = FilterType(wire.FilterTypeAbsoluteRange)
)

// A SubscriptionFilter limits the objects a subscription delivers. Start is
// used by FilterTypeAbsoluteStart and FilterTypeAbsoluteRange, EndGroup only
// by FilterTypeAbsoluteRange, where it is the last group delivered.
type SubscriptionFilter struct {
	Type     FilterType
	Start    Location
	EndGroup uint64
}

// NextGroupStartFilter starts the subscription at the beginning of the group
// after the largest object.
func NextGroupStartFilter() SubscriptionFilter {
	return SubscriptionFilter{Type: FilterTypeNextGroupStart}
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
	return SubscriptionFilter{Type: FilterTypeAbsoluteRange, Start: start, EndGroup: endGroup}
}

func (f SubscriptionFilter) toWire() (wire.SubscriptionFilter, error) {
	w := wire.SubscriptionFilter{FilterType: uint64(f.Type)}
	switch f.Type {
	case FilterTypeNextGroupStart, FilterTypeLargestObject:
	case FilterTypeAbsoluteStart:
		w.Start = wire.Location{Group: f.Start.Group, Object: f.Start.Object}
	case FilterTypeAbsoluteRange:
		if f.EndGroup < f.Start.Group {
			return w, fmt.Errorf("%w: end group %d before start group %d", errInvalidFilter, f.EndGroup, f.Start.Group)
		}
		w.Start = wire.Location{Group: f.Start.Group, Object: f.Start.Object}
		w.EndGroupDelta = f.EndGroup - f.Start.Group
	default:
		return w, fmt.Errorf("%w: unknown type %d", errInvalidFilter, f.Type)
	}
	return w, nil
}

func filterFromWire(w wire.SubscriptionFilter) SubscriptionFilter {
	f := SubscriptionFilter{
		Type:  FilterType(w.FilterType),
		Start: Location{Group: w.Start.Group, Object: w.Start.Object},
	}
	if f.Type == FilterTypeAbsoluteRange {
		f.EndGroup = w.Start.Group + w.EndGroupDelta
	}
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
			Type:  wire.ParameterTypeSubscriptionFilter,
			Bytes: w.Append(nil),
		})
		return nil
	}
}

// deliveryRange is the range of locations a publisher may send for a
// subscription, resolved from its filter when it is accepted.
type deliveryRange struct {
	start    Location
	endGroup uint64
	bounded  bool
}

// resolveFilter computes the delivery range of filter, which is nil for an
// unfiltered subscription. largest is the largest object announced in
// SUBSCRIBE_OK, or nil if nothing was published yet.
func resolveFilter(filter *SubscriptionFilter, largest *Location) deliveryRange {
	if filter == nil {
		return deliveryRange{}
	}
	switch filter.Type {
	case FilterTypeLargestObject:
		if largest == nil {
			return deliveryRange{}
		}
		if largest.Object == math.MaxUint64 {
			return deliveryRange{start: Location{Group: largest.Group + 1}}
		}
		return deliveryRange{start: Location{Group: largest.Group, Object: largest.Object + 1}}
	case FilterTypeNextGroupStart:
		if largest == nil {
			return deliveryRange{}
		}
		return deliveryRange{start: Location{Group: largest.Group + 1}}
	case FilterTypeAbsoluteRange:
		return deliveryRange{start: filter.Start, endGroup: filter.EndGroup, bounded: true}
	}
	return deliveryRange{start: filter.Start}
}

func (d deliveryRange) containsGroup(group uint64) bool {
	return group >= d.start.Group && (!d.bounded || group <= d.endGroup)
}

func (d deliveryRange) contains(l Location) bool {
	return d.containsGroup(l.Group) && l.Compare(d.start) >= 0
}

// minObjectID returns the smallest object ID of group that passes the filter.
func (d deliveryRange) minObjectID(group uint64) uint64 {
	if group == d.start.Group {
		return d.start.Object
	}
	return 0
}
