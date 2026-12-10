package wire

import (
	"errors"
	"fmt"
	"io"
	"math"
)

// Bit positions and masks of the fetch object serialization flags.
const (
	fetchBitObjectIDDelta uint = 2
	fetchBitGroupIDDelta  uint = 3
	fetchBitPriority      uint = 4
	fetchBitProperties    uint = 5
	fetchBitDatagram      uint = 6

	fetchSubgroupIDModeMask uint64 = 0b0000_0011

	// Serialization flags below 128 are a bit field.
	fetchFlagsMax uint64 = 0x7f
)

// Encodings of the subgroup ID, the two least significant bits of the
// serialization flags.
const (
	// FetchSubgroupIDModeZero omits the subgroup ID, it is 0.
	FetchSubgroupIDModeZero uint8 = 0
	// FetchSubgroupIDModePrior omits the subgroup ID, it is the prior object's.
	FetchSubgroupIDModePrior uint8 = 1
	// FetchSubgroupIDModePriorPlusOne omits the subgroup ID, it is the prior
	// object's plus one.
	FetchSubgroupIDModePriorPlusOne uint8 = 2
	// FetchSubgroupIDModeExplicit carries the subgroup ID in the object.
	FetchSubgroupIDModeExplicit uint8 = 3
)

// Serialization flag values at or above 128 (Table 8).
const (
	FetchEndOfGroup       uint64 = 0x80
	FetchEndOfTrack       uint64 = 0x81
	FetchEndOfNonExistent uint64 = 0x8c
	FetchEndOfUnknown     uint64 = 0x10c
	FetchEndOfTimedOut    uint64 = 0x20c
	FetchEndOfGone        uint64 = 0x40c
)

// Errors of the fetch stream object encoding. They map to MALFORMED_OBJECT
// and DELTA_ENCODING_OVERFLOW session termination codes.
var (
	errInvalidSerializationFlags = fmt.Errorf("invalid fetch object serialization flags: %w", ErrMalformedObject)

	ErrMalformedObject       = errors.New("malformed fetch object")
	ErrDeltaEncodingOverflow = errors.New("delta encoding overflow")
)

// wiregen:skip
type FetchObject struct {
	flags uint64

	// GroupID and ObjectID carry the decoded IDs when the object is parsed.
	// They are not serialized, the wire format carries deltas.
	GroupID  uint64
	ObjectID uint64

	// Payload carries the object payload when the object is written.
	Payload []byte
	// PayloadReader carries the object payload when the object is parsed. It
	// is valid until the next read from the parser it came from.
	PayloadReader io.Reader

	GroupIDDelta      uint64         `proto:"varint,if=HasGroupIDDelta"`
	SubgroupID        uint64         `proto:"varint,if=explicitSubgroupID"`
	ObjectIDDelta     uint64         `proto:"varint,if=HasObjectIDDelta"`
	PublisherPriority uint8          `proto:"byte,if=HasPriority"`
	Properties        []KeyValuePair `proto:"kvp_list_tlv,if=HasProperties"`
	PayloadLength     uint64         `proto:"varint"`
}

func NewEndOfGroup() *FetchObject {
	return &FetchObject{flags: FetchEndOfGroup}
}

func NewEndOfTrack() *FetchObject {
	return &FetchObject{flags: FetchEndOfTrack}
}

func NewEndOfNonExistentRange(groupIDDelta, objectIDDelta uint64) *FetchObject {
	return newEndOfRange(FetchEndOfNonExistent, groupIDDelta, objectIDDelta)
}

func NewEndOfUnknownRange(groupIDDelta, objectIDDelta uint64) *FetchObject {
	return newEndOfRange(FetchEndOfUnknown, groupIDDelta, objectIDDelta)
}

func NewEndOfTimedOutRange(groupIDDelta, objectIDDelta uint64) *FetchObject {
	return newEndOfRange(FetchEndOfTimedOut, groupIDDelta, objectIDDelta)
}

func NewEndOfGoneRange(groupIDDelta, objectIDDelta uint64) *FetchObject {
	return newEndOfRange(FetchEndOfGone, groupIDDelta, objectIDDelta)
}

func newEndOfRange(flags, groupIDDelta, objectIDDelta uint64) *FetchObject {
	return &FetchObject{
		flags:         flags,
		GroupIDDelta:  groupIDDelta,
		ObjectIDDelta: objectIDDelta,
	}
}

func (m *FetchObject) Type() ControlMessageType {
	return ControlMessageType(m.flags)
}

// validate rejects a serialization flags value that is neither a bit field
// nor one of the defined indicator values (Section 11.4.1).
func (m *FetchObject) validate() error {
	if m.flags <= fetchFlagsMax || isIndicator(m.flags) {
		return nil
	}
	return fmt.Errorf("%w: %v", errInvalidSerializationFlags, m.flags)
}

func isIndicator(flags uint64) bool {
	switch flags {
	case FetchEndOfGroup, FetchEndOfTrack,
		FetchEndOfNonExistent, FetchEndOfUnknown,
		FetchEndOfTimedOut, FetchEndOfGone:
		return true
	}
	return false
}

// IsEndOfRange reports whether the flags are one of the four End of Range
// indicators (Section 11.4.2).
func (m *FetchObject) IsEndOfRange() bool {
	switch m.flags {
	case FetchEndOfNonExistent, FetchEndOfUnknown, FetchEndOfTimedOut, FetchEndOfGone:
		return true
	}
	return false
}

// IsEndOfGroupOrTrack reports whether the flags are the End of Group or End
// of Track marker (Section 11.4.2.2).
func (m *FetchObject) IsEndOfGroupOrTrack() bool {
	return m.flags == FetchEndOfGroup || m.flags == FetchEndOfTrack
}

func (m *FetchObject) IsEndOfGroup() bool {
	return m.flags == FetchEndOfGroup
}

func (m *FetchObject) IsEndOfTrack() bool {
	return m.flags == FetchEndOfTrack
}

func (m *FetchObject) SubgroupIDMode() uint8 {
	return uint8(m.flags & fetchSubgroupIDModeMask)
}

func (m *FetchObject) SetSubgroupIDMode(v uint8) {
	switch v {
	case FetchSubgroupIDModeZero, FetchSubgroupIDModePrior, FetchSubgroupIDModePriorPlusOne, FetchSubgroupIDModeExplicit:
		m.flags = m.flags&^fetchSubgroupIDModeMask | uint64(v)
	default:
		panic(fmt.Sprintf("invalid fetch subgroup id mode: %d", v))
	}
}

// explicitSubgroupID reports whether the subgroup ID field is present. A
// datagram object has no subgroup ID and the mode bits are ignored.
func (m *FetchObject) explicitSubgroupID() bool {
	return !m.Datagram() && m.SubgroupIDMode() == FetchSubgroupIDModeExplicit
}

func (m *FetchObject) HasObjectIDDelta() bool {
	return getBit(m.flags, fetchBitObjectIDDelta)
}

func (m *FetchObject) SetHasObjectIDDelta(v bool) {
	m.flags = setBit(m.flags, fetchBitObjectIDDelta, v)
}

func (m *FetchObject) HasGroupIDDelta() bool {
	return getBit(m.flags, fetchBitGroupIDDelta)
}

func (m *FetchObject) SetHasGroupIDDelta(v bool) {
	m.flags = setBit(m.flags, fetchBitGroupIDDelta, v)
}

func (m *FetchObject) HasPriority() bool {
	return getBit(m.flags, fetchBitPriority)
}

func (m *FetchObject) SetHasPriority(v bool) {
	m.flags = setBit(m.flags, fetchBitPriority, v)
}

func (m *FetchObject) HasProperties() bool {
	return getBit(m.flags, fetchBitProperties)
}

func (m *FetchObject) SetHasProperties(v bool) {
	m.flags = setBit(m.flags, fetchBitProperties, v)
}

func (m *FetchObject) Datagram() bool {
	return getBit(m.flags, fetchBitDatagram)
}

func (m *FetchObject) SetDatagram(v bool) {
	m.flags = setBit(m.flags, fetchBitDatagram, v)
}

// fetchState carries the prior object state a fetch stream needs to decode
// the delta encoding of Section 11.4. The group order is the FETCH's
// GROUP_ORDER parameter, it decides the direction of the group ID deltas.
type fetchState struct {
	groupOrder uint8
	// first is true until the first entry after the FETCH_HEADER.
	first bool

	priorGroupID  uint64
	priorObjectID uint64
	// The subgroup ID and priority come from the last actual object. They
	// survive End of Range indicators, which carry neither.
	priorSubgroupID  uint64
	hasPriorSubgroup bool
	priorPriority    uint8
	hasPriorPriority bool
}

func newFetchState(groupOrder uint8) *fetchState {
	return &fetchState{groupOrder: groupOrder, first: true}
}

// decodeObject fills in the decoded GroupID, ObjectID, SubgroupID and
// PublisherPriority of a parsed object and advances the prior object state.
func (st *fetchState) decodeObject(o *FetchObject) error {
	switch {
	case o.IsEndOfRange():
		return st.decodeEndOfRange(o)
	case o.IsEndOfGroupOrTrack():
		if st.first {
			return fmt.Errorf("%w: end of group or track without prior object", ErrMalformedObject)
		}
		// No fields are present. The prior object is the last object in its
		// group or in the track and its ID becomes 2^64-1.
		o.GroupID = st.priorGroupID
		o.ObjectID = math.MaxUint64
		st.priorObjectID = math.MaxUint64
		st.first = false
		return nil
	}

	if st.first {
		// The first object carries both deltas as absolute IDs.
		if !o.HasGroupIDDelta() || !o.HasObjectIDDelta() {
			return fmt.Errorf("%w: first object without both deltas", ErrMalformedObject)
		}
		o.GroupID, o.ObjectID = o.GroupIDDelta, o.ObjectIDDelta
	} else {
		if o.HasGroupIDDelta() {
			var (
				groupID uint64
				ok      bool
			)
			if st.groupOrder == GroupOrderDescending {
				groupID, ok = subDelta(st.priorGroupID, o.GroupIDDelta)
			} else {
				groupID, ok = addDelta(st.priorGroupID, o.GroupIDDelta)
			}
			if !ok {
				return fmt.Errorf("%w: group ID delta %v", ErrDeltaEncodingOverflow, o.GroupIDDelta)
			}
			o.GroupID = groupID
		} else {
			o.GroupID = st.priorGroupID
		}

		switch {
		case !o.HasObjectIDDelta():
			// The Object ID is the prior Object's ID plus one, regardless of
			// which group it belongs to.
			objectID, ok := addUint64(st.priorObjectID, 1)
			if !ok {
				return fmt.Errorf("%w: object ID prior %v", ErrDeltaEncodingOverflow, st.priorObjectID)
			}
			o.ObjectID = objectID
		case o.HasGroupIDDelta():
			// The Object ID Delta is the absolute Object ID.
			o.ObjectID = o.ObjectIDDelta
		default:
			// The Object ID is the prior Object's ID plus the Object ID
			// Delta + 2.
			objectID, ok := addUint64(st.priorObjectID, o.ObjectIDDelta)
			if !ok {
				return fmt.Errorf("%w: object ID delta %v", ErrDeltaEncodingOverflow, o.ObjectIDDelta)
			}
			objectID, ok = addUint64(objectID, 2)
			if !ok {
				return fmt.Errorf("%w: object ID delta %v", ErrDeltaEncodingOverflow, o.ObjectIDDelta)
			}
			o.ObjectID = objectID
		}
	}

	if !o.Datagram() {
		if err := st.decodeSubgroupID(o); err != nil {
			return err
		}
		st.priorSubgroupID, st.hasPriorSubgroup = o.SubgroupID, true
	}

	if o.HasPriority() {
		st.priorPriority, st.hasPriorPriority = o.PublisherPriority, true
	} else {
		if !st.hasPriorPriority {
			return fmt.Errorf("%w: priority without prior object", ErrMalformedObject)
		}
		o.PublisherPriority = st.priorPriority
	}

	st.priorGroupID, st.priorObjectID = o.GroupID, o.ObjectID
	st.first = false
	return nil
}

// decodeEndOfRange decodes the IDs of an End of Range indicator. As the
// first entry after the FETCH_HEADER both deltas are absolute, otherwise
// they are deltas from the prior object or indicator.
func (st *fetchState) decodeEndOfRange(o *FetchObject) error {
	if st.first {
		o.GroupID, o.ObjectID = o.GroupIDDelta, o.ObjectIDDelta
		st.first = false
		st.priorGroupID, st.priorObjectID = o.GroupID, o.ObjectID
		return nil
	}

	var (
		groupID uint64
		ok      bool
	)
	if st.groupOrder == GroupOrderDescending {
		if o.GroupIDDelta > st.priorGroupID {
			return fmt.Errorf("%w: group ID delta %v", ErrDeltaEncodingOverflow, o.GroupIDDelta)
		}
		groupID = st.priorGroupID - o.GroupIDDelta
	} else {
		groupID, ok = addUint64(st.priorGroupID, o.GroupIDDelta)
		if !ok {
			return fmt.Errorf("%w: group ID delta %v", ErrDeltaEncodingOverflow, o.GroupIDDelta)
		}
	}
	o.GroupID = groupID

	if o.GroupIDDelta == 0 {
		// The Object ID is the prior Object ID plus the Object ID Delta + 1.
		objectID, ok := addDelta(st.priorObjectID, o.ObjectIDDelta)
		if !ok {
			return fmt.Errorf("%w: object ID delta %v", ErrDeltaEncodingOverflow, o.ObjectIDDelta)
		}
		o.ObjectID = objectID
	} else {
		// The Object ID Delta is the absolute Object ID in the new group.
		o.ObjectID = o.ObjectIDDelta
	}

	st.priorGroupID, st.priorObjectID = o.GroupID, o.ObjectID
	return nil
}

func (st *fetchState) decodeSubgroupID(o *FetchObject) error {
	switch o.SubgroupIDMode() {
	case FetchSubgroupIDModeZero:
		o.SubgroupID = 0
	case FetchSubgroupIDModePrior:
		if !st.hasPriorSubgroup {
			return fmt.Errorf("%w: subgroup ID without prior object", ErrMalformedObject)
		}
		o.SubgroupID = st.priorSubgroupID
	case FetchSubgroupIDModePriorPlusOne:
		if !st.hasPriorSubgroup {
			return fmt.Errorf("%w: subgroup ID without prior object", ErrMalformedObject)
		}
		subgroupID, ok := addUint64(st.priorSubgroupID, 1)
		if !ok {
			return fmt.Errorf("%w: subgroup ID %v", ErrDeltaEncodingOverflow, st.priorSubgroupID)
		}
		o.SubgroupID = subgroupID
	case FetchSubgroupIDModeExplicit:
	default:
		panic(fmt.Sprintf("invalid fetch subgroup id mode: %d", o.SubgroupIDMode()))
	}
	return nil
}

// addUint64 returns a + b, reporting whether the result fits in a uint64.
func addUint64(a, b uint64) (uint64, bool) {
	if b > math.MaxUint64-a {
		return 0, false
	}
	return a + b, true
}

// addDelta returns a + delta + 1, reporting whether the result fits in a
// uint64.
func addDelta(a, delta uint64) (uint64, bool) {
	if delta == math.MaxUint64 || a > math.MaxUint64-delta-1 {
		return 0, false
	}
	return a + delta + 1, true
}

// subDelta returns a - (delta + 1), reporting whether the result fits.
func subDelta(a, delta uint64) (uint64, bool) {
	if delta == math.MaxUint64 || delta+1 > a {
		return 0, false
	}
	return a - (delta + 1), true
}
