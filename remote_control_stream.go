package moqtransport

import (
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/mengelbart/moqtransport/internal/wire"
)

type remoteControlStream struct {
	logger *slog.Logger
	r      messageReader
	s      *Session

	// goAwayReceived is only touched from readMessages.
	goAwayReceived bool
}

func newRemoteControlStream(msg *wire.Setup, r messageReader, s *Session) *remoteControlStream {
	rcs := &remoteControlStream{
		logger: defaultLogger.With("stream", "remote_control"),
		r:      r,
		s:      s,
	}
	rcs.logger.Debug("remote control stream created", "setup", msg)
	return rcs
}

// readMessages reads from the remote control stream until it fails. It must be
// called from a goroutine tracked by the session WaitGroup.
func (s *remoteControlStream) readMessages() {
	for {
		msg, err := s.r.Read()
		if err != nil {
			if se, ok := sessionParseError(err); ok {
				s.s.closeWithError(se)
				return
			}
			if errors.Is(err, io.ErrUnexpectedEOF) {
				s.s.closeWithError(&SessionError{
					Code:   uint64(ErrorCodeMalformedMessage),
					Reason: err.Error(),
				})
				return
			}
			s.s.closeOnError(&SessionError{Code: uint64(ErrorCodeClosedControlStream), Reason: fmt.Sprintf("control stream closed: %v", err)})
			return
		}
		switch msg := msg.(type) {
		case *wire.GoAway:
			if s.goAwayReceived {
				s.s.closeWithError(&SessionError{
					Code:   uint64(ErrorCodeUnexpectedMessage),
					Reason: "duplicate GOAWAY on control stream",
				})
				return
			}
			s.goAwayReceived = true
			if err := s.s.onGoAway(msg); err != nil {
				s.s.closeWithError(err)
				return
			}
		default:
			s.s.closeWithError(&SessionError{
				Code:   uint64(ErrorCodeUnexpectedMessage),
				Reason: fmt.Sprintf("unexpected control message type: %T", msg),
			})
			return
		}
	}
}
