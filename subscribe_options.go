package moqtransport

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/mengelbart/moqtransport/internal/wire"
)

var (
	errInvalidGroupOrder = errors.New("invalid group order")
	errNegativeDuration  = errors.New("duration must not be negative")
	errPropertyTooLong   = errors.New("property value exceeds 2^16-1 bytes")
)

const maxPropertyValueLength = 1<<16 - 1

// GroupOrder says in which order the groups of a subscription are delivered.
type GroupOrder uint8

const (
	// GroupOrderPublisher leaves the order to the publisher's preference. It
	// is not sent on the wire.
	GroupOrderPublisher  GroupOrder = 0
	GroupOrderAscending  GroupOrder = GroupOrder(wire.GroupOrderAscending)
	GroupOrderDescending GroupOrder = GroupOrder(wire.GroupOrderDescending)
)

// DefaultSubscriberPriority is the subscriber priority of a subscription that
// does not set one.
const DefaultSubscriberPriority = wire.DefaultSubscriberPriority

// A Location identifies an object in a track by group and object ID.
type Location struct {
	Group  uint64
	Object uint64
}

// Compare returns -1, 0 or 1 if l is less than, equal to or greater than o.
func (l Location) Compare(o Location) int {
	switch {
	case l.Group < o.Group:
		return -1
	case l.Group > o.Group:
		return 1
	case l.Object < o.Object:
		return -1
	case l.Object > o.Object:
		return 1
	}
	return 0
}

// A Property is a track or object property. An odd Type carries Bytes, an
// even Type carries Value.
type Property struct {
	Type  uint64
	Value uint64
	Bytes []byte
}

func propertiesToWire(props []Property) ([]wire.KeyValuePair, error) {
	if len(props) == 0 {
		return nil, nil
	}
	pairs := make([]wire.KeyValuePair, 0, len(props))
	for _, p := range props {
		if p.Type%2 == 1 && len(p.Bytes) > maxPropertyValueLength {
			return nil, errPropertyTooLong
		}
		pairs = append(pairs, wire.KeyValuePair{Type: p.Type, Varint: p.Value, Bytes: p.Bytes})
	}
	return pairs, nil
}

func propertiesFromWire(pairs []wire.KeyValuePair) []Property {
	if len(pairs) == 0 {
		return nil
	}
	props := make([]Property, 0, len(pairs))
	for _, p := range pairs {
		props = append(props, Property{Type: p.Type, Value: p.Varint, Bytes: p.Bytes})
	}
	return props
}

// millis converts a millisecond count from the wire, saturating instead of
// overflowing.
func millis(v uint64) time.Duration {
	if v > uint64(math.MaxInt64/int64(time.Millisecond)) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(v) * time.Millisecond
}

func toMillis(d time.Duration) (uint64, error) {
	if d < 0 {
		return 0, errNegativeDuration
	}
	return uint64(d.Milliseconds()), nil
}

// setParameter replaces the parameter of the same type in params or appends p.
func setParameter(params []wire.Parameter, p wire.Parameter) []wire.Parameter {
	i := slices.IndexFunc(params, func(q wire.Parameter) bool { return q.Type == p.Type })
	if i >= 0 {
		params[i] = p
		return params
	}
	return append(params, p)
}

// parameterViolation is the session error for an invalid parameter list.
func parameterViolation(err error) *SessionError {
	return &SessionError{
		Code:   uint64(ErrorCodeInvalidParameter),
		Reason: fmt.Sprintf("invalid parameters: %v", err),
	}
}

// isParameterParseError reports parameter parse failures.
func isParameterParseError(err error) bool {
	return errors.Is(err, wire.ErrUnknownParameter) || errors.Is(err, wire.ErrParameterScope) ||
		errors.Is(err, wire.ErrUnknownFilterType)
}

// sessionParseError maps wire parse errors that require closing the session to
// their corresponding SessionError.
func sessionParseError(err error) (*SessionError, bool) {
	switch {
	case errors.Is(err, wire.ErrParameterTypeOverflow), errors.Is(err, wire.ErrFilterEndOverflow):
		return &SessionError{Code: uint64(ErrorCodeDeltaEncodingOverflow), Reason: err.Error()}, true
	case errors.Is(err, wire.ErrFieldLengthExceeded):
		return &SessionError{
			Code:   uint64(ErrorCodeFieldLengthExceeded),
			Reason: err.Error(),
		}, true
	case errors.Is(err, wire.ErrInvalidTrackNamespace):
		return &SessionError{
			Code:   uint64(ErrorCodeInvalidTrackNamespace),
			Reason: err.Error(),
		}, true
	case errors.Is(err, wire.ErrEmptyTrackName):
		return &SessionError{
			Code:   uint64(ErrorCodeProtocolViolation),
			Reason: err.Error(),
		}, true
	case errors.Is(err, wire.ErrMalformedKeyValue):
		return &SessionError{
			Code:   uint64(ErrorCodeMalformedKeyValue),
			Reason: err.Error(),
		}, true
	case errors.Is(err, wire.ErrDuplicateOption):
		return &SessionError{
			Code:   uint64(ErrorCodeInvalidParameter),
			Reason: err.Error(),
		}, true
	case errors.Is(err, wire.ErrLengthMismatch):
		return &SessionError{
			Code:   uint64(ErrorCodeMalformedMessage),
			Reason: err.Error(),
		}, true
	case errors.Is(err, wire.ErrUnexpectedMessage):
		return &SessionError{
			Code:   uint64(ErrorCodeUnexpectedMessage),
			Reason: err.Error(),
		}, true
	case errors.Is(err, wire.ErrInvalidStreamHeader):
		return &SessionError{
			Code:   uint64(ErrorCodeInvalidStreamHeader),
			Reason: err.Error(),
		}, true
	case errors.Is(err, wire.ErrMalformedObject):
		return &SessionError{
			Code:   uint64(ErrorCodeMalformedObject),
			Reason: err.Error(),
		}, true
	case errors.Is(err, wire.ErrDeltaEncodingOverflow):
		return &SessionError{
			Code:   uint64(ErrorCodeDeltaEncodingOverflow),
			Reason: err.Error(),
		}, true
	case isParameterParseError(err):
		return parameterViolation(err), true
	default:
		return nil, false
	}
}

// WithSubscriberPriority sets the priority of the subscription relative to
// other subscriptions and fetches in the session. Lower values are delivered
// first. The default is DefaultSubscriberPriority.
func WithSubscriberPriority(priority uint8) OutgoingSubscribeRequestOption {
	return func(r *OutgoingSubscribeRequest) error {
		r.parameters = setParameter(r.parameters, wire.Parameter{
			Type:  wire.ParameterTypeSubscriberPriority,
			Uint8: priority,
		})
		return nil
	}
}

// WithGroupOrder asks the publisher to deliver groups in ascending or
// descending order. Without it, the publisher's preference applies.
func WithGroupOrder(order GroupOrder) OutgoingSubscribeRequestOption {
	return func(r *OutgoingSubscribeRequest) error {
		if order != GroupOrderAscending && order != GroupOrderDescending {
			return fmt.Errorf("%w: %d", errInvalidGroupOrder, order)
		}
		r.parameters = setParameter(r.parameters, wire.Parameter{
			Type:  wire.ParameterTypeGroupOrder,
			Uint8: uint8(order),
		})
		return nil
	}
}

// WithPaused sets the initial paused state. A paused subscription is
// established, but the publisher sends no objects. The default is false.
// Changing the paused state after establishment is not supported.
func WithPaused(paused bool) OutgoingSubscribeRequestOption {
	return func(r *OutgoingSubscribeRequest) error {
		var v uint8
		if paused {
			v = 1
		}
		r.parameters = setParameter(r.parameters, wire.Parameter{
			Type:  wire.ParameterTypePaused,
			Uint8: v,
		})
		return nil
	}
}

// WithIncludeProperties asks whether the SUBSCRIBE_OK should include track properties.
// The default is true.
func WithIncludeProperties(include bool) OutgoingSubscribeRequestOption {
	return func(r *OutgoingSubscribeRequest) error {
		var v uint8
		if include {
			v = 1
		}
		r.parameters = setParameter(r.parameters, wire.Parameter{
			Type:  wire.ParameterTypeIncludeProperties,
			Uint8: v,
		})
		return nil
	}
}

func withMillisParameter(t uint64, d time.Duration) OutgoingSubscribeRequestOption {
	return func(r *OutgoingSubscribeRequest) error {
		ms, err := toMillis(d)
		if err != nil {
			return err
		}
		r.parameters = setParameter(r.parameters, wire.Parameter{Type: t, Varint: ms})
		return nil
	}
}

// WithSubgroupDeliveryTimeout sets the SUBGROUP_DELIVERY_TIMEOUT of the
// subscription, at millisecond granularity.
func WithSubgroupDeliveryTimeout(d time.Duration) OutgoingSubscribeRequestOption {
	return withMillisParameter(wire.ParameterTypeSubgroupDeliveryTimeout, d)
}

// WithObjectDeliveryTimeout sets the OBJECT_DELIVERY_TIMEOUT of the
// subscription, at millisecond granularity.
func WithObjectDeliveryTimeout(d time.Duration) OutgoingSubscribeRequestOption {
	return withMillisParameter(wire.ParameterTypeObjectDeliveryTimeout, d)
}

// WithRendezvousTimeout sets how long a relay should hold the subscription
// waiting for a publisher of the track to appear, at millisecond granularity.
func WithRendezvousTimeout(d time.Duration) OutgoingSubscribeRequestOption {
	return withMillisParameter(wire.ParameterTypeRendezvousTimeout, d)
}

// WithNewGroupRequest asks a publisher that supports dynamic groups to start a
// new group. largestGroup is the largest group ID known to the subscriber plus
// one, or zero if it knows none.
func WithNewGroupRequest(largestGroup uint64) OutgoingSubscribeRequestOption {
	return func(r *OutgoingSubscribeRequest) error {
		r.parameters = setParameter(r.parameters, wire.Parameter{
			Type:   wire.ParameterTypeNewGroupRequest,
			Varint: largestGroup,
		})
		return nil
	}
}

// subscribeParameters are the parameters of a received SUBSCRIBE with their
// defaults applied.
type subscribeParameters struct {
	subscriberPriority      uint8
	groupOrder              GroupOrder
	paused                  bool
	subgroupDeliveryTimeout time.Duration
	objectDeliveryTimeout   time.Duration
	rendezvousTimeout       time.Duration
	newGroupRequest         uint64
	hasNewGroupRequest      bool
	includeProperties       bool
	filter                  *LocationFilter
}

// parseSubscribeParameters validates and reads a SUBSCRIBE parameter list. An
// error requires closing the session with INVALID_PARAMETER or DELTA_ENCODING_OVERFLOW.
func parseSubscribeParameters(params []wire.Parameter) (subscribeParameters, error) {
	if err := wire.ValidateParameters(wire.ScopeSubscribe, params); err != nil {
		return subscribeParameters{}, err
	}
	p := subscribeParameters{
		subscriberPriority:      wire.Uint8ParameterValue(params, wire.ParameterTypeSubscriberPriority, wire.DefaultSubscriberPriority),
		groupOrder:              GroupOrder(wire.Uint8ParameterValue(params, wire.ParameterTypeGroupOrder, uint8(GroupOrderPublisher))),
		paused:                  wire.Uint8ParameterValue(params, wire.ParameterTypePaused, wire.DefaultPaused) == 1,
		includeProperties:       wire.Uint8ParameterValue(params, wire.ParameterTypeIncludeProperties, wire.DefaultIncludeProperties) == 1,
		subgroupDeliveryTimeout: millis(wire.VarintParameterValue(params, wire.ParameterTypeSubgroupDeliveryTimeout, 0)),
		objectDeliveryTimeout:   millis(wire.VarintParameterValue(params, wire.ParameterTypeObjectDeliveryTimeout, 0)),
		rendezvousTimeout:       millis(wire.VarintParameterValue(params, wire.ParameterTypeRendezvousTimeout, wire.DefaultRendezvousTimeout)),
	}
	for _, q := range params {
		if q.Type == wire.ParameterTypeNewGroupRequest {
			p.newGroupRequest = q.Varint
			p.hasNewGroupRequest = true
		}
	}
	if data, ok := wire.BytesParameterValue(params, wire.ParameterTypeLocationFilter); ok {
		w, err := wire.ParseLocationFilter(data)
		if err != nil {
			return subscribeParameters{}, err
		}
		if w.FilterType != wire.FilterTypeNone {
			f := filterFromWire(w)
			p.filter = &f
		}
	}
	return p, nil
}

// acceptConfig collects the AcceptOptions of one Accept call.
type acceptConfig struct {
	msg           wire.SubscribeOk
	explicitAlias bool
}

// An AcceptOption configures the SUBSCRIBE_OK sent by
// IncomingSubscribeRequest.Accept.
type AcceptOption func(*acceptConfig) error

// WithTrackAlias makes Accept use alias instead of the one the session
// allocates for the track. Accept fails if alias already refers to a
// different track in the session.
func WithTrackAlias(alias uint64) AcceptOption {
	return func(c *acceptConfig) error {
		c.msg.TrackAlias = alias
		c.explicitAlias = true
		return nil
	}
}

// WithExpires tells the subscriber that the publisher intends to end the
// subscription after d, at millisecond granularity. Zero means no expiry.
func WithExpires(d time.Duration) AcceptOption {
	return func(c *acceptConfig) error {
		ms, err := toMillis(d)
		if err != nil {
			return err
		}
		c.msg.Parameters = setParameter(c.msg.Parameters, wire.Parameter{
			Type:   wire.ParameterTypeExpires,
			Varint: ms,
		})
		return nil
	}
}

// PublicationState describes the track's published or received objects.
// Its zero value represents a track with no objects.
type PublicationState struct {
	largest    Location
	hasLargest bool
}

// LargestObject declares the largest location published or received in the
// track, including objects on other sessions and objects still arriving.
func LargestObject(l Location) PublicationState {
	return PublicationState{
		largest:    l,
		hasLargest: true,
	}
}

// NoObjects declares that no object has been published or received in the track.
func NoObjects() PublicationState {
	return PublicationState{}
}

// WithTrackProperties sets the track properties sent in SUBSCRIBE_OK.
func WithTrackProperties(props ...Property) AcceptOption {
	return func(c *acceptConfig) error {
		pairs, err := propertiesToWire(props)
		if err != nil {
			return err
		}
		c.msg.Properties = pairs
		return nil
	}
}
