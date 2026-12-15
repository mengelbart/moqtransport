package wire

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/mengelbart/moqtransport/varint"
)

const (
	ParameterTypeObjectDeliveryTimeout   uint64 = 0x02
	ParameterTypeAuthorizationToken      uint64 = 0x03
	ParameterTypeRendezvousTimeout       uint64 = 0x04
	ParameterTypeSubgroupDeliveryTimeout uint64 = 0x06
	ParameterTypeExpires                 uint64 = 0x08
	ParameterTypeLargestObject           uint64 = 0x09
	ParameterTypeFillTimeout             uint64 = 0x0A
	ParameterTypePaused                  uint64 = 0x11
	ParameterTypeSubscriberPriority      uint64 = 0x20
	ParameterTypeLocationFilter          uint64 = 0x21
	ParameterTypeGroupOrder              uint64 = 0x22
	ParameterTypeFillParameters          uint64 = 0x23
	ParameterTypeSubgroupFilter          uint64 = 0x25
	ParameterTypeObjectIDFilter          uint64 = 0x26
	ParameterTypePriorityFilter          uint64 = 0x27
	ParameterTypeObjectPropertyFilter    uint64 = 0x28
	ParameterTypeTrackPropertyFilter     uint64 = 0x29
	ParameterTypeNewGroupRequest         uint64 = 0x32
	ParameterTypeTrackNamespacePrefix    uint64 = 0x34
	ParameterTypeIncludeProperties       uint64 = 0x35
	ParameterTypeSubscribeTracksID       uint64 = 0x36
)

type ParameterEncoding uint8

const (
	ParameterEncodingUint8 ParameterEncoding = iota + 1
	ParameterEncodingVarint
	ParameterEncodingLocation
	ParameterEncodingBytes
	ParameterEncodingNamespace
	ParameterEncodingLocationFilter
	ParameterEncodingParameters
)

// ParameterScope identifies the message a parameter list belongs to. For
// REQUEST_UPDATE and REQUEST_OK it names the request the message refers to.
type ParameterScope uint32

const (
	ScopeSubscribe ParameterScope = 1 << iota
	ScopeSubscribeOk
	ScopePublish
	ScopePublishOk
	ScopeFetch
	ScopeTrackStatus
	ScopeTrackStatusOk
	ScopePublishNamespace
	ScopeSubscribeNamespace
	ScopeSubscribeTracks
	ScopeRequestUpdateSubscribe
	ScopeRequestUpdateFetch
	ScopeRequestUpdateNamespace
	ScopeRequestUpdateOther
	ScopeRequestUpdateOk
	ScopeFillParameters
	ScopePublishStateNotify
	ScopeRequestUpdateTracks
	ScopeFetchOk
	ScopeNamespaceOk
)

const scopeRequestUpdateAny = ScopeRequestUpdateSubscribe | ScopeRequestUpdateFetch | ScopeRequestUpdateNamespace | ScopeRequestUpdateOther | ScopeRequestUpdateTracks

const scopeObjectFilters = ScopeSubscribe | ScopeFetch | ScopeSubscribeTracks | ScopeRequestUpdateSubscribe | ScopeFillParameters

const (
	DefaultSubscriberPriority uint8  = 128
	DefaultPaused             uint8  = 0
	DefaultIncludeProperties  uint8  = 1
	DefaultRendezvousTimeout  uint64 = 0
	DefaultExpires            uint64 = 0
)

const (
	GroupOrderAscending  uint8 = 0x1
	GroupOrderDescending uint8 = 0x2
)

type parameterDefinition struct {
	name     string
	encoding ParameterEncoding
	scopes   ParameterScope
	repeat   bool
	// min and max bound uint8 values, max is unbounded when zero.
	min, max uint8
}

var parameterDefinitions = map[uint64]parameterDefinition{
	ParameterTypeObjectDeliveryTimeout: {
		name:     "OBJECT_DELIVERY_TIMEOUT",
		encoding: ParameterEncodingVarint,
		scopes:   ScopePublish | ScopeSubscribe | ScopeSubscribeTracks | ScopeRequestUpdateSubscribe,
	},
	ParameterTypeAuthorizationToken: {
		name:     "AUTHORIZATION_TOKEN",
		encoding: ParameterEncodingBytes,
		scopes: ScopePublish | ScopeSubscribe | scopeRequestUpdateAny | ScopeSubscribeNamespace |
			ScopeSubscribeTracks | ScopePublishNamespace | ScopeTrackStatus | ScopeFetch,
	},
	ParameterTypeRendezvousTimeout: {
		name:     "RENDEZVOUS_TIMEOUT",
		encoding: ParameterEncodingVarint,
		scopes:   ScopeSubscribe,
	},
	ParameterTypeSubgroupDeliveryTimeout: {
		name:     "SUBGROUP_DELIVERY_TIMEOUT",
		encoding: ParameterEncodingVarint,
		scopes:   ScopePublish | ScopeSubscribe | ScopeSubscribeTracks | ScopeRequestUpdateSubscribe,
	},
	ParameterTypeExpires: {
		name:     "EXPIRES",
		encoding: ParameterEncodingVarint,
		scopes:   ScopeSubscribeOk | ScopePublish | ScopePublishOk | ScopeRequestUpdateOk | ScopeTrackStatusOk | ScopeFetchOk | ScopeNamespaceOk,
	},
	ParameterTypeLargestObject: {
		name:     "LARGEST_OBJECT",
		encoding: ParameterEncodingLocation,
		scopes:   ScopeSubscribeOk | ScopePublish | ScopeRequestUpdateOk | ScopeTrackStatusOk | ScopeFetchOk | ScopePublishStateNotify,
	},
	ParameterTypeFillTimeout: {
		name:     "FILL_TIMEOUT",
		encoding: ParameterEncodingVarint,
		scopes:   ScopeFetch | ScopeFillParameters,
	},
	ParameterTypePaused: {
		name:     "PAUSED",
		encoding: ParameterEncodingUint8,
		scopes:   ScopeSubscribe | ScopeRequestUpdateSubscribe | ScopePublish | ScopeSubscribeTracks | ScopeRequestUpdateTracks | ScopePublishStateNotify,
		max:      1,
	},
	ParameterTypeSubscriberPriority: {
		name:     "SUBSCRIBER_PRIORITY",
		encoding: ParameterEncodingUint8,
		scopes:   ScopeSubscribe | ScopeFetch | ScopeRequestUpdateSubscribe | ScopeRequestUpdateFetch | ScopePublish | ScopeSubscribeTracks | ScopeFillParameters,
	},
	ParameterTypeLocationFilter: {
		name:     "LOCATION_FILTER",
		encoding: ParameterEncodingLocationFilter,
		scopes:   ScopeSubscribe | ScopePublish | ScopeFetch | ScopeSubscribeTracks | ScopeRequestUpdateSubscribe | ScopePublishStateNotify | ScopeFillParameters,
	},
	ParameterTypeGroupOrder: {
		name:     "GROUP_ORDER",
		encoding: ParameterEncodingUint8,
		scopes:   ScopeSubscribe | ScopePublish | ScopeFetch | ScopeSubscribeTracks | ScopeFillParameters,
		min:      GroupOrderAscending,
		max:      GroupOrderDescending,
	},
	ParameterTypeFillParameters: {
		name: "FILL_PARAMETERS", encoding: ParameterEncodingParameters,
		scopes: ScopeSubscribe | ScopeSubscribeTracks | ScopePublish | ScopeRequestUpdateSubscribe,
	},
	ParameterTypeSubgroupFilter: {
		name: "SUBGROUP_FILTER", encoding: ParameterEncodingBytes, scopes: scopeObjectFilters, repeat: true,
	},
	ParameterTypeObjectIDFilter: {
		name: "OBJECTID_FILTER", encoding: ParameterEncodingBytes, scopes: scopeObjectFilters, repeat: true,
	},
	ParameterTypePriorityFilter: {
		name: "PRIORITY_FILTER", encoding: ParameterEncodingBytes, scopes: scopeObjectFilters, repeat: true,
	},
	ParameterTypeObjectPropertyFilter: {
		name: "OBJECT_PROPERTY_FILTER", encoding: ParameterEncodingBytes, scopes: scopeObjectFilters, repeat: true,
	},
	ParameterTypeTrackPropertyFilter: {
		name: "TRACK_PROPERTY_FILTER", encoding: ParameterEncodingBytes, scopes: ScopeSubscribeTracks | ScopeRequestUpdateTracks, repeat: true,
	},
	ParameterTypeNewGroupRequest: {
		name:     "NEW_GROUP_REQUEST",
		encoding: ParameterEncodingVarint,
		scopes:   ScopeSubscribe | ScopeRequestUpdateSubscribe,
	},
	ParameterTypeTrackNamespacePrefix: {
		name:     "TRACK_NAMESPACE_PREFIX",
		encoding: ParameterEncodingNamespace,
		scopes:   ScopeRequestUpdateNamespace | ScopeRequestUpdateTracks,
	},
	ParameterTypeIncludeProperties: {
		name: "INCLUDE_PROPERTIES", encoding: ParameterEncodingUint8,
		scopes: ScopeSubscribe | ScopeFetch | ScopeTrackStatus | ScopeSubscribeTracks, max: 1,
	},
	ParameterTypeSubscribeTracksID: {
		name: "SUBSCRIBE_TRACKS_ID", encoding: ParameterEncodingVarint, scopes: ScopePublish,
	},
}

// Parameter validation errors close the session with INVALID_PARAMETER.
var (
	ErrUnknownParameter   = errors.New("unknown parameter type")
	ErrParameterScope     = errors.New("parameter not allowed in message")
	ErrDuplicateParameter = errors.New("duplicate parameter")
	ErrParameterValue     = errors.New("invalid parameter value")

	ErrParameterTypeOverflow = errors.New("parameter type exceeds 2^64-1")
)

// Parameter is a Message Parameter. Only the value field matching the encoding
// of Type is used.
type Parameter struct {
	Type       uint64
	Uint8      uint8
	Varint     uint64
	Location   Location
	Bytes      []byte
	Namespace  [][]byte
	Parameters []Parameter
}

func (p *Parameter) Encoding() ParameterEncoding {
	return parameterDefinitions[p.Type].encoding
}

// append_v23 writes the value. An unknown type has no encoding and writes
// nothing.
func (p *Parameter) append_v23(buf []byte) []byte {
	switch p.Encoding() {
	case ParameterEncodingUint8:
		buf = append(buf, p.Uint8)
	case ParameterEncodingVarint:
		buf = varint.Append(buf, p.Varint)
	case ParameterEncodingLocation:
		buf = p.Location.append_v23(buf)
	case ParameterEncodingBytes:
		buf = varint.Append(buf, uint64(len(p.Bytes)))
		buf = append(buf, p.Bytes...)
	case ParameterEncodingNamespace:
		buf = varint.Append(buf, uint64(len(p.Namespace)))
		for _, v := range p.Namespace {
			buf = varint.Append(buf, uint64(len(v)))
			buf = append(buf, v...)
		}
	case ParameterEncodingLocationFilter:
		buf = append(buf, p.Bytes...)
	case ParameterEncodingParameters:
		buf = appendParameters_v23(buf, p.Parameters)
	}
	return buf
}

func (p *Parameter) parse_v23(r messageReader) error {
	var err error
	switch p.Encoding() {
	case ParameterEncodingUint8:
		p.Uint8, err = r.ReadByte()
		return err
	case ParameterEncodingVarint:
		p.Varint, err = varint.Read(r)
		return err
	case ParameterEncodingLocation:
		return p.Location.parse_v23(r)
	case ParameterEncodingBytes:
		n, err := varint.Read(r)
		if err != nil {
			return err
		}
		p.Bytes, err = readBytes(r, n)
		return err
	case ParameterEncodingNamespace:
		n, err := varint.Read(r)
		if err != nil {
			return err
		}
		p.Namespace = make([][]byte, 0, min(n, 32))
		for range n {
			l, err := varint.Read(r)
			if err != nil {
				return err
			}
			v, err := readBytes(r, l)
			if err != nil {
				return err
			}
			p.Namespace = append(p.Namespace, v)
		}
		return nil
	case ParameterEncodingLocationFilter:
		f, err := parseLocationFilter(r)
		if err != nil {
			return err
		}
		p.Bytes = f.Append(nil)
		return nil
	case ParameterEncodingParameters:
		p.Parameters, err = parseParameterList_v23(r, true)
		return err
	}
	return fmt.Errorf("%w: 0x%x", ErrUnknownParameter, p.Type)
}

func compareParameters(a, b Parameter) int {
	if a.Type < b.Type {
		return -1
	}
	if a.Type > b.Type {
		return 1
	}
	return 0
}

// appendParameters_v23 writes a count prefixed parameter list, encoding each
// type as a delta from the previous one. The parameters are sorted by type
// first, because a delta encoding cannot express a decreasing sequence.
func appendParameters_v23(buf []byte, params []Parameter) []byte {
	if !slices.IsSortedFunc(params, compareParameters) {
		params = slices.Clone(params)
		slices.SortStableFunc(params, compareParameters)
	}
	buf = varint.Append(buf, uint64(len(params)))
	prev := uint64(0)
	for i := range params {
		buf = varint.Append(buf, params[i].Type-prev)
		buf = params[i].append_v23(buf)
		prev = params[i].Type
	}
	return buf
}

func parseParameters_v23(r messageReader) ([]Parameter, error) {
	return parseParameterList_v23(r, false)
}

func parseParameterList_v23(r messageReader, fill bool) ([]Parameter, error) {
	count, err := varint.Read(r)
	if err != nil {
		return nil, err
	}
	params := make([]Parameter, 0, min(count, 32))
	prev := uint64(0)
	for range count {
		delta, err := varint.Read(r)
		if err != nil {
			return nil, err
		}
		if delta > math.MaxUint64-prev {
			return nil, ErrParameterTypeOverflow
		}
		p := Parameter{Type: prev + delta}
		if fill && p.Type == ParameterTypeFillParameters {
			return nil, fmt.Errorf("%w: nested FILL_PARAMETERS", ErrParameterScope)
		}
		if err := p.parse_v23(r); err != nil {
			return nil, err
		}
		prev = p.Type
		params = append(params, p)
	}
	return params, nil
}

// ValidateParameters checks a parameter list against the definitions for
// scope. The returned error wraps one of the Err* sentinels.
func ValidateParameters(scope ParameterScope, params []Parameter) error {
	seen := make(map[uint64]struct{}, len(params))
	for i := range params {
		p := &params[i]
		def, ok := parameterDefinitions[p.Type]
		if !ok {
			return fmt.Errorf("%w: 0x%x", ErrUnknownParameter, p.Type)
		}
		if def.scopes&scope == 0 {
			return fmt.Errorf("%w: %s", ErrParameterScope, def.name)
		}
		if _, dup := seen[p.Type]; dup && !def.repeat {
			return fmt.Errorf("%w: %s", ErrDuplicateParameter, def.name)
		}
		seen[p.Type] = struct{}{}
		if def.encoding == ParameterEncodingUint8 && (p.Uint8 < def.min || (def.max > 0 && p.Uint8 > def.max)) {
			return fmt.Errorf("%w: %s %d", ErrParameterValue, def.name, p.Uint8)
		}
		if def.encoding == ParameterEncodingLocationFilter {
			if _, err := ParseLocationFilter(p.Bytes); err != nil {
				return err
			}
		}
		if def.encoding == ParameterEncodingParameters {
			if err := ValidateParameters(ScopeFillParameters, p.Parameters); err != nil {
				return err
			}
		}
	}
	return nil
}

func findParameter(params []Parameter, t uint64) (*Parameter, bool) {
	for i := range params {
		if params[i].Type == t {
			return &params[i], true
		}
	}
	return nil, false
}

// Uint8ParameterValue returns the first parameter of type t, or def when absent.
func Uint8ParameterValue(params []Parameter, t uint64, def uint8) uint8 {
	if p, ok := findParameter(params, t); ok {
		return p.Uint8
	}
	return def
}

// VarintParameterValue returns the first parameter of type t, or def when absent.
func VarintParameterValue(params []Parameter, t uint64, def uint64) uint64 {
	if p, ok := findParameter(params, t); ok {
		return p.Varint
	}
	return def
}

// BytesParameterValue returns the first parameter of type t and whether it was present.
func BytesParameterValue(params []Parameter, t uint64) ([]byte, bool) {
	if p, ok := findParameter(params, t); ok {
		return p.Bytes, true
	}
	return nil, false
}

// AllBytesParameterValues returns the values of every parameter of type t in order.
func AllBytesParameterValues(params []Parameter, t uint64) [][]byte {
	var values [][]byte
	for i := range params {
		if params[i].Type == t {
			values = append(values, params[i].Bytes)
		}
	}
	return values
}

// LocationParameterValue returns the first parameter of type t and whether it was present.
func LocationParameterValue(params []Parameter, t uint64) (Location, bool) {
	if p, ok := findParameter(params, t); ok {
		return p.Location, true
	}
	return Location{}, false
}
