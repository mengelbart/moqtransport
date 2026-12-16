package main

import (
	"log"
	"strings"
	"time"

	"github.com/mengelbart/moqtransport"
)

type handler struct {
	endpoint  *endpoint
	sessionID uint64
}

func (h *handler) HandleGoAway(newSessionURI string, timeout time.Duration) {
	log.Printf("sessionNr: %d got goaway, new session URI: %s, timeout: %v", h.sessionID, newSessionURI, timeout)
}

func (h *handler) HandleSubscribe(r *moqtransport.IncomingSubscribeRequest) {
	log.Printf("got subscribe request, sessionID: %d", h.sessionID)
	ns := tupleToStringList(r.Namespace())
	if !h.endpoint.publish {
		log.Printf("sessionNr: %d got unexpected subscribe request: %v", h.sessionID, ns)
		r.Reject(moqtransport.RequestErrorCodeDoesNotExist, "endpoint does not publish any tracks") //nolint:errcheck
		return
	}
	if !tupleEqual(ns, h.endpoint.namespace) || string(r.Name()) != h.endpoint.trackname {
		log.Printf("got unexpected subscribe namespace/track: %v/%v, expected %v/%v", ns, r.Name(), h.endpoint.namespace, h.endpoint.trackname)
		r.Reject(moqtransport.RequestErrorCodeDoesNotExist, "unknown track")
		return
	}
	h.endpoint.lock.Lock()
	defer h.endpoint.lock.Unlock()
	state := moqtransport.NoObjects()
	if h.endpoint.largestObject != nil {
		state = moqtransport.LargestObject(*h.endpoint.largestObject)
	}
	if err := r.Accept(state); err != nil {
		log.Printf("failed to accept subscription: %v", err)
		return
	}

	log.Printf("sessionNr: %d accepted subscription for %v--%v", h.sessionID, strings.Join(ns, "/"), string(r.Name()))
	h.endpoint.publishers[r] = struct{}{}
}

func tupleToStringList(tuple [][]byte) []string {
	list := []string{}
	for _, t := range tuple {
		list = append(list, string(t))
	}
	return list
}
