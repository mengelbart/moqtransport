package moqtransport

import (
	"errors"
	"sync"

	"github.com/mengelbart/moqtransport/varint"
)

var errTrackAliasInUse = errors.New("track alias is used by another track")

// trackAliasAllocator assigns the track aliases this session uses as a
// publisher. A full track name keeps its alias for the lifetime of the
// session, and an alias never refers to two tracks.
type trackAliasAllocator struct {
	lock    sync.Mutex
	next    uint64
	byName  map[string]uint64
	byAlias map[uint64]string
}

func newTrackAliasAllocator() *trackAliasAllocator {
	return &trackAliasAllocator{
		byName:  make(map[string]uint64),
		byAlias: make(map[uint64]string),
	}
}

// fullTrackNameKey encodes a full track name as an unambiguous map key.
func fullTrackNameKey(namespace [][]byte, name []byte) string {
	buf := varint.Append(nil, uint64(len(namespace)))
	for _, field := range namespace {
		buf = varint.Append(buf, uint64(len(field)))
		buf = append(buf, field...)
	}
	buf = varint.Append(buf, uint64(len(name)))
	buf = append(buf, name...)
	return string(buf)
}

// alias returns the alias of the track, allocating one on first use.
func (a *trackAliasAllocator) alias(namespace [][]byte, name []byte) uint64 {
	key := fullTrackNameKey(namespace, name)
	a.lock.Lock()
	defer a.lock.Unlock()
	if alias, ok := a.byName[key]; ok {
		return alias
	}
	for {
		if _, used := a.byAlias[a.next]; !used {
			break
		}
		a.next++
	}
	alias := a.next
	a.next++
	a.byName[key] = alias
	a.byAlias[alias] = key
	return alias
}

// reserve binds alias to the track. It fails if alias already refers to a
// different track.
func (a *trackAliasAllocator) reserve(namespace [][]byte, name []byte, alias uint64) error {
	key := fullTrackNameKey(namespace, name)
	a.lock.Lock()
	defer a.lock.Unlock()
	if owner, ok := a.byAlias[alias]; ok {
		if owner != key {
			return errTrackAliasInUse
		}
		return nil
	}
	a.byAlias[alias] = key
	if _, ok := a.byName[key]; !ok {
		a.byName[key] = alias
	}
	return nil
}
