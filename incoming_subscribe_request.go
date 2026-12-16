package moqtransport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/mengelbart/moqtransport/internal/wire"
	"github.com/mengelbart/moqtransport/quic"
)

var (
	errRedirectURIFromClient   = errors.New("only servers may redirect to another connect URI")
	errRedirectEmptyName       = errors.New("redirect needs a non-empty track name")
	errSubscriptionClosed      = errors.New("subscription is closed")
	errSubscriptionNotAccepted = errors.New("subscription was not accepted")
	errSubgroupsOpen           = errors.New("subscription has open subgroups")
	errSubscriptionCancelled   = errors.New("subscription was cancelled by the subscriber")
	errInvalidObjectStatus     = errors.New("invalid object status")
	errSubscriptionAccepted    = errors.New("subscription was already accepted")
)

// ErrSubscriptionPaused is returned when sending objects on a paused subscription.
var ErrSubscriptionPaused = errors.New("subscription is paused")

type IncomingSubscribeRequest struct {
	logger  *slog.Logger
	session *Session
	stream  *requestStream
	ctx     context.Context
	cancel  context.CancelCauseFunc

	namespace [][]byte
	name      []byte
	params    subscribeParameters

	// lock protects subscription state; it is not held across transport I/O.
	lock        sync.Mutex
	trackAlias  uint64
	delivery    deliveryRange
	accepted    bool
	closed      bool
	goAwaySent  bool
	streamCount uint64
	subgroups   map[*Subgroup]struct{}
	// openLock serializes OpenSubgroup with Close across stream opening.
	openLock sync.Mutex
	endOnce  sync.Once
}

func newIncomingSubscribeRequest(msg *wire.Subscribe, params subscribeParameters, session *Session, stream *requestStream) *IncomingSubscribeRequest {
	ctx, cancel := context.WithCancelCause(session.ctx)
	isr := &IncomingSubscribeRequest{
		logger:     defaultLogger,
		session:    session,
		stream:     stream,
		ctx:        ctx,
		cancel:     cancel,
		namespace:  msg.TrackNamespace,
		name:       msg.TrackName,
		params:     params,
		trackAlias: 0,
		subgroups:  map[*Subgroup]struct{}{},
	}
	isr.logger.Debug("incoming subscribe request created", "requestID", msg.RequestID, "namespace", msg.TrackNamespace, "trackName", msg.TrackName)
	return isr
}

// readMessages reads from the request stream until it ends. A reset of the
// stream by the subscriber cancels the subscription. It must be called from a
// goroutine tracked by the session WaitGroup.
func (r *IncomingSubscribeRequest) readMessages() {
	for {
		msg, err := r.stream.Read()
		if err != nil {
			if se, ok := sessionParseError(err); ok {
				r.session.closeWithError(se)
			} else if errors.Is(err, io.ErrUnexpectedEOF) {
				r.session.closeOnError(&SessionError{Code: uint64(ErrorCodeMalformedMessage), Reason: err.Error()})
			} else if !errors.Is(err, io.EOF) {
				r.cancelled(err)
			}
			return
		}
		switch msg := msg.(type) {
		case *wire.RequestUpdate:
			if err := wire.ValidateParameters(wire.ScopeRequestUpdateSubscribe, msg.Parameters); err != nil {
				r.session.closeWithError(parameterViolation(err))
				return
			}
			// TODO
		case *wire.GoAway:
			r.session.closeWithError(&SessionError{
				Code:   uint64(ErrorCodeProtocolViolation),
				Reason: "GOAWAY received by request receiver",
			})
			return
		case *wire.PublishStateNotify:
			r.session.closeWithError(&SessionError{
				Code:   uint64(ErrorCodeRoleViolation),
				Reason: "PUBLISH_STATE_NOTIFY received by publisher",
			})
			return
		default:
			r.session.closeWithError(&SessionError{
				Code:   uint64(ErrorCodeUnexpectedMessage),
				Reason: fmt.Sprintf("unexpected message type: %T", msg),
			})
			return
		}
	}
}

// Accept answers the request with SUBSCRIBE_OK. The track alias is the one the
// session allocated for the track unless WithTrackAlias sets one. The caller
// state must reflect the track's publication state at acceptance, including
// objects published or received on other sessions.
func (r *IncomingSubscribeRequest) Accept(state PublicationState, options ...AcceptOption) error {
	var c acceptConfig
	if state.hasLargest {
		c.msg.Parameters = append(c.msg.Parameters, wire.Parameter{
			Type:     wire.ParameterTypeLargestObject,
			Location: wire.Location{Group: state.largest.Group, Object: state.largest.Object},
		})
	}
	for _, opt := range options {
		if err := opt(&c); err != nil {
			return err
		}
	}
	if !r.params.includeProperties {
		c.msg.Properties = nil
	}
	if err := r.markAccepted(&c); err != nil {
		return err
	}
	r.logger.Debug("accepting subscribe request", "trackAlias", c.msg.TrackAlias)
	if err := r.stream.Write(&c.msg); err != nil {
		r.cancelled(err)
		return err
	}
	return nil
}

// markAccepted assigns the track alias of c and records the request as
// accepted.
func (r *IncomingSubscribeRequest) markAccepted(c *acceptConfig) error {
	r.lock.Lock()
	defer r.lock.Unlock()
	if r.closed {
		return errSubscriptionClosed
	}
	if r.accepted {
		return errSubscriptionAccepted
	}
	var largest *Location
	if l, ok := wire.LocationParameterValue(c.msg.Parameters, wire.ParameterTypeLargestObject); ok {
		largest = &Location{Group: l.Group, Object: l.Object}
	}
	f := r.params.filter
	if c.explicitAlias {
		if err := r.session.publishedAliases.reserve(r.namespace, r.name, c.msg.TrackAlias); err != nil {
			return err
		}
	} else {
		c.msg.TrackAlias = r.session.publishedAliases.alias(r.namespace, r.name)
	}
	r.trackAlias = c.msg.TrackAlias
	r.delivery = resolveFilter(f, largest)
	r.accepted = true
	return nil
}

// TrackAlias returns the track alias sent in SUBSCRIBE_OK, valid once Accept
// succeeded.
func (r *IncomingSubscribeRequest) TrackAlias() uint64 {
	r.lock.Lock()
	defer r.lock.Unlock()
	return r.trackAlias
}

// Context is cancelled once the subscription ended, either by Close, Reject or
// Redirect or because the subscriber cancelled it. The cause names the reason.
func (r *IncomingSubscribeRequest) Context() context.Context {
	return r.ctx
}

// cancelled ends the subscription after the request stream failed. Open
// subgroups are reset and the subscription state is dropped.
func (r *IncomingSubscribeRequest) cancelled(err error) {
	r.cancelledWithCode(err, StreamResetErrorCodeCancelled)
}

func (r *IncomingSubscribeRequest) cancelledWithCode(err error, code StreamResetErrorCode) {
	r.lock.Lock()
	if r.closed {
		r.lock.Unlock()
		return
	}
	r.closed = true
	subgroups := make([]*Subgroup, 0, len(r.subgroups))
	for sg := range r.subgroups {
		subgroups = append(subgroups, sg)
	}
	r.lock.Unlock()

	r.logger.Debug("subscription cancelled", "error", err)
	r.stream.cancel(code)
	for _, sg := range subgroups {
		sg.stream.Reset(uint32(code))
	}
	r.end(fmt.Errorf("%w: %w", errSubscriptionCancelled, err))
}

func (r *IncomingSubscribeRequest) end(err error) {
	r.endOnce.Do(r.session.requestEnded)
	r.cancel(err)
}

// Reject answers the request with REQUEST_ERROR and asks the peer not to retry.
func (r *IncomingSubscribeRequest) Reject(code RequestErrorCode, reason string) {
	r.sendRequestError(&wire.RequestError{
		ErrorCode:   uint64(code),
		ErrorReason: reason,
	})
}

// RejectRetry answers the request with REQUEST_ERROR and tells the peer it may
// retry after retryAfter.
func (r *IncomingSubscribeRequest) RejectRetry(code RequestErrorCode, reason string, retryAfter time.Duration) {
	r.sendRequestError(&wire.RequestError{
		ErrorCode:     uint64(code),
		RetryInterval: uint64(retryAfter.Milliseconds()) + 1,
		ErrorReason:   reason,
	})
}

// Redirect answers the request with REQUEST_ERROR code REDIRECT pointing to
// the track given by namespace and name, which must not be empty. An empty uri
// means the current session, and only servers may set one. On error, nothing is
// sent.
func (r *IncomingSubscribeRequest) Redirect(uri string, namespace [][]byte, name []byte) error {
	if uri != "" && r.session.conn.Perspective() == quic.PerspectiveClient {
		return errRedirectURIFromClient
	}
	if len(name) == 0 {
		return errRedirectEmptyName
	}
	r.sendRequestError(&wire.RequestError{
		ErrorCode: uint64(RequestErrorCodeRedirect),
		Details: []wire.KeyValuePair{wire.RedirectDetail(wire.Redirect{
			ConnectURI:     uri,
			TrackNamespace: namespace,
			TrackName:      name,
		})},
	})
	return nil
}

// GoAway sends GOAWAY on the request stream, asking the subscriber to re-issue
// the request on the session at uri, or the current session if uri is empty.
// Only servers may pass a non-empty uri. timeout is announced to the peer as
// the time the request stays open, truncated to milliseconds; zero means no
// specific timeout. After a nonzero timeout the request stream is reset with
// GOING_AWAY if still open.
func (r *IncomingSubscribeRequest) GoAway(uri string, timeout time.Duration) error {
	if uri != "" && r.session.conn.Perspective() == quic.PerspectiveClient {
		return ErrGoAwayURIFromClient
	}
	if timeout < 0 {
		return fmt.Errorf("GOAWAY timeout must not be negative: %v", timeout)
	}
	r.lock.Lock()
	if r.closed {
		r.lock.Unlock()
		return errSubscriptionClosed
	}
	if r.goAwaySent {
		r.lock.Unlock()
		return ErrGoAwaySent
	}
	r.goAwaySent = true
	r.lock.Unlock()

	r.logger.Debug("sending GOAWAY on request stream", "uri", uri, "timeout", timeout)
	err := r.stream.Write(&wire.GoAway{
		NewSessionURI: uri,
		Timeout:       uint64(timeout.Milliseconds()),
	})
	if err != nil {
		r.cancelled(err)
		return err
	}
	if ms := timeout.Milliseconds(); ms > 0 {
		deadline := time.Now().Add(time.Duration(ms) * time.Millisecond)
		return r.session.goTracked(func() {
			timer := time.NewTimer(time.Until(deadline))
			defer timer.Stop()
			select {
			case <-timer.C:
				r.cancelledWithCode(errors.New("GOAWAY timeout expired"), StreamResetErrorCodeGoingAway)
			case <-r.ctx.Done():
			}
		})
	}
	return nil
}

func (r *IncomingSubscribeRequest) sendRequestError(msg *wire.RequestError) {
	r.lock.Lock()
	r.closed = true
	r.lock.Unlock()
	defer r.end(errSubscriptionClosed)
	if err := r.stream.Write(msg); err != nil {
		r.logger.Error("failed to send request error", "error", err)
		r.stream.cancel(StreamResetErrorCodeCancelled)
		return
	}
	if err := r.stream.Close(); err != nil {
		r.stream.cancel(StreamResetErrorCodeCancelled)
	}
}

// SendDatagram sends one object with a payload as a datagram. Errors from the
// connection, e.g. a datagram exceeding the maximum size, are returned to the
// caller so it can fall back to a subgroup. It returns ErrSubscriptionPaused
// if the subscription is paused. The request must first be accepted.
func (r *IncomingSubscribeRequest) SendDatagram(groupID, objectID uint64, priority uint8, endOfGroup bool, payload []byte) error {
	msg := &wire.DatagramObject{
		GroupID:           groupID,
		ObjectID:          objectID,
		PublisherPriority: priority,
		ObjectPayload:     payload,
	}
	msg.SetEndOfGroup(endOfGroup)
	return r.sendDatagram(msg)
}

// SendDatagramStatus sends a status-only object, e.g. end of group or end of
// track, as a datagram. It returns ErrSubscriptionPaused if the subscription
// is paused. The request must first be accepted.
func (r *IncomingSubscribeRequest) SendDatagramStatus(groupID, objectID uint64, priority uint8, status ObjectStatus) error {
	if !status.valid() {
		return errInvalidObjectStatus
	}
	msg := &wire.DatagramObject{
		GroupID:           groupID,
		ObjectID:          objectID,
		PublisherPriority: priority,
		ObjectStatus:      uint64(status),
	}
	msg.SetStatus(true)
	return r.sendDatagram(msg)
}

func (r *IncomingSubscribeRequest) sendDatagram(msg *wire.DatagramObject) error {
	r.lock.Lock()
	if r.closed {
		r.lock.Unlock()
		return errSubscriptionClosed
	}
	if err := r.checkDelivery(r.delivery.contains(Location{Group: msg.GroupID, Object: msg.ObjectID})); err != nil {
		r.lock.Unlock()
		return err
	}
	msg.TrackAlias = r.trackAlias
	r.lock.Unlock()

	msg.SetZeroObjectID(msg.ObjectID == 0)
	r.logger.Debug("sending datagram", "trackAlias", msg.TrackAlias, "groupID", msg.GroupID, "objectID", msg.ObjectID, "status", msg.Status())
	return r.session.conn.SendDatagram(msg.AppendDatagram(nil))
}

// OpenSubgroup opens a data stream for a subgroup of the subscription. Every
// subgroup must be closed or reset before the subscription can be closed.
// It returns ErrSubscriptionPaused if the subscription is paused. The request
// must first be accepted.
func (r *IncomingSubscribeRequest) OpenSubgroup(groupID, subgroupID uint64, priority uint8) (*Subgroup, error) {
	r.openLock.Lock()
	defer r.openLock.Unlock()

	r.lock.Lock()
	if r.closed {
		r.lock.Unlock()
		return nil, errSubscriptionClosed
	}
	if err := r.checkDelivery(r.delivery.containsGroup(groupID)); err != nil {
		r.lock.Unlock()
		return nil, err
	}
	trackAlias := r.trackAlias
	minObjectID := r.delivery.minObjectID(groupID)
	objectIDBounded := r.delivery.objectBounded && groupID == r.delivery.endGroup
	maxObjectID := r.delivery.endObject
	r.lock.Unlock()

	stream, err := r.session.conn.OpenUniStream()
	if err != nil {
		return nil, err
	}
	// Stream Count includes streams that are reset before the subgroup header
	// is written, because the transport stream has already been opened.
	r.lock.Lock()
	if r.streamCount < PublishDoneUnknownStreamCount {
		r.streamCount++
	}
	r.lock.Unlock()
	var subgroup *Subgroup
	subgroup, err = newSubgroup(stream, r.session.version, trackAlias, groupID, subgroupID, priority, func() {
		r.subgroupDone(subgroup)
	})
	if err != nil {
		return nil, err
	}
	r.lock.Lock()
	if r.closed {
		r.lock.Unlock()
		subgroup.Reset(StreamResetErrorCodeCancelled)
		return nil, errSubscriptionClosed
	}
	r.subgroups[subgroup] = struct{}{}
	r.lock.Unlock()
	subgroup.minObjectID = minObjectID
	subgroup.maxObjectID = maxObjectID
	subgroup.objectIDBounded = objectIDBounded
	return subgroup, nil
}

// checkDelivery combines the paused state and location filter. Range filters
// will add further constraints when supported. The caller holds r.lock.
func (r *IncomingSubscribeRequest) checkDelivery(inLocationFilter bool) error {
	if !r.accepted {
		return errSubscriptionNotAccepted
	}
	if r.params.paused {
		return ErrSubscriptionPaused
	}
	if !inLocationFilter {
		return ErrOutsideFilter
	}
	return nil
}

func (r *IncomingSubscribeRequest) subgroupDone(sg *Subgroup) {
	r.lock.Lock()
	defer r.lock.Unlock()
	delete(r.subgroups, sg)
}

// Close ends the subscription with PUBLISH_DONE and finishes the request
// stream. It fails while a subgroup of the subscription is still open.
func (r *IncomingSubscribeRequest) Close(status PublishDoneStatusCode, reason string) error {
	r.openLock.Lock()
	defer r.openLock.Unlock()

	r.lock.Lock()
	if r.closed {
		r.lock.Unlock()
		return errSubscriptionClosed
	}
	if !r.accepted {
		r.lock.Unlock()
		return errSubscriptionNotAccepted
	}
	if len(r.subgroups) > 0 {
		r.lock.Unlock()
		return errSubgroupsOpen
	}
	r.closed = true
	streamCount := r.streamCount
	r.lock.Unlock()
	defer r.end(errSubscriptionClosed)

	r.logger.Debug("closing subscription", "status", status, "streamCount", streamCount)
	if err := r.stream.Write(&wire.PublishDone{
		StatusCode:  uint64(status),
		StreamCount: streamCount,
		ErrorReason: reason,
	}); err != nil {
		r.stream.cancel(StreamResetErrorCodeCancelled)
		return err
	}
	if err := r.stream.Close(); err != nil {
		r.stream.cancel(StreamResetErrorCodeCancelled)
		return err
	}
	return nil
}

// SubscriberPriority returns the priority the subscriber requested, or
// DefaultSubscriberPriority if it set none.
func (r *IncomingSubscribeRequest) SubscriberPriority() uint8 {
	return r.params.subscriberPriority
}

// GroupOrder returns the group order the subscriber requested, or
// GroupOrderPublisher if it left the choice to the publisher.
func (r *IncomingSubscribeRequest) GroupOrder() GroupOrder {
	return r.params.groupOrder
}

// Paused reports whether the subscriber initially requested a paused
// subscription. Changing the paused state after establishment is not supported.
func (r *IncomingSubscribeRequest) Paused() bool {
	return r.params.paused
}

// SubgroupDeliveryTimeout returns the SUBGROUP_DELIVERY_TIMEOUT the
// subscriber requested, zero if it set none.
func (r *IncomingSubscribeRequest) SubgroupDeliveryTimeout() time.Duration {
	return r.params.subgroupDeliveryTimeout
}

// ObjectDeliveryTimeout returns the OBJECT_DELIVERY_TIMEOUT the subscriber
// requested, zero if it set none.
func (r *IncomingSubscribeRequest) ObjectDeliveryTimeout() time.Duration {
	return r.params.objectDeliveryTimeout
}

// RendezvousTimeout returns how long the subscriber is willing to wait for a
// publisher of the track to appear. Zero asks for an immediate answer.
func (r *IncomingSubscribeRequest) RendezvousTimeout() time.Duration {
	return r.params.rendezvousTimeout
}

// LocationFilter returns the location filter the subscriber requested and false if
// the subscription is unfiltered. Objects outside the filter are refused with
// ErrOutsideFilter once the request is accepted.
func (r *IncomingSubscribeRequest) LocationFilter() (LocationFilter, bool) {
	if r.params.filter == nil {
		return LocationFilter{}, false
	}
	return *r.params.filter, true
}

// NewGroupRequest returns the NEW_GROUP_REQUEST value and whether the
// subscriber sent one.
func (r *IncomingSubscribeRequest) NewGroupRequest() (uint64, bool) {
	return r.params.newGroupRequest, r.params.hasNewGroupRequest
}

func (r *IncomingSubscribeRequest) Namespace() [][]byte {
	return r.namespace
}

func (r *IncomingSubscribeRequest) Name() []byte {
	return r.name
}
