// Hand-written, see wiregen:skip on FetchObject.

package wire

import (
	"fmt"

	"github.com/mengelbart/moqtransport/varint"
)

func (m *FetchObject) append_v23(buf []byte) []byte {
	switch {
	case m.IsEndOfGroupOrTrack():
		// No fields are present.
		return buf
	case m.IsEndOfRange():
		// The Group ID Delta, Object ID Delta and Object Payload Length are
		// present.
		buf = varint.Append(buf, uint64(m.GroupIDDelta))
		buf = varint.Append(buf, uint64(m.ObjectIDDelta))
		buf = varint.Append(buf, 0)
		return buf
	}
	if m.HasGroupIDDelta() {
		buf = varint.Append(buf, uint64(m.GroupIDDelta))
	}
	if m.explicitSubgroupID() {
		buf = varint.Append(buf, uint64(m.SubgroupID))
	}
	if m.HasObjectIDDelta() {
		buf = varint.Append(buf, uint64(m.ObjectIDDelta))
	}
	if m.HasPriority() {
		buf = append(buf, m.PublisherPriority)
	}
	if m.HasProperties() {
		PropertiesBuf := appendKeyValuePairs_v23(nil, m.Properties)
		buf = varint.Append(buf, uint64(len(PropertiesBuf)))
		buf = append(buf, PropertiesBuf...)
	}
	buf = varint.Append(buf, uint64(m.PayloadLength))
	return buf
}

func (m *FetchObject) parse_v23(r messageReader) error {
	var err error

	switch {
	case m.IsEndOfGroupOrTrack():
		// No fields are present.
		return nil
	case m.IsEndOfRange():
		m.GroupIDDelta, err = varint.Read(r)
		if err != nil {
			return err
		}
		m.ObjectIDDelta, err = varint.Read(r)
		if err != nil {
			return err
		}
		m.PayloadLength, err = varint.Read(r)
		if err != nil {
			return err
		}
		if m.PayloadLength != 0 {
			return fmt.Errorf("%w: end of range with payload length %v", ErrMalformedObject, m.PayloadLength)
		}
		return nil
	}

	if m.HasGroupIDDelta() {
		m.GroupIDDelta, err = varint.Read(r)
		if err != nil {
			return err
		}
	}

	if m.explicitSubgroupID() {
		m.SubgroupID, err = varint.Read(r)
		if err != nil {
			return err
		}
	}

	if m.HasObjectIDDelta() {
		m.ObjectIDDelta, err = varint.Read(r)
		if err != nil {
			return err
		}
	}

	if m.HasPriority() {
		m.PublisherPriority, err = r.ReadByte()
		if err != nil {
			return err
		}
	}

	if m.HasProperties() {
		m.Properties, err = parseKeyValuePairsTLV_v23(r)
		if err != nil {
			return err
		}
	}

	m.PayloadLength, err = varint.Read(r)
	if err != nil {
		return err
	}

	return nil
}
