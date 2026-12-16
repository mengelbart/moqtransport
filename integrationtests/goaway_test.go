package integrationtests

import (
	"context"
	"testing"
	"time"

	"github.com/mengelbart/moqtransport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type goAway struct {
	uri     string
	timeout time.Duration
}

func waitForGoAway(t *testing.T, received <-chan goAway) goAway {
	t.Helper()
	select {
	case g := <-received:
		return g
	case <-testContext(t).Done():
		require.FailNow(t, "timeout waiting for GOAWAY")
		return goAway{}
	}
}

func TestGoAwayRejectsLaterRequests(t *testing.T) {
	forEachTransport(t, func(t *testing.T, tr transport) {
		received := make(chan goAway, 1)
		clientHandler := &testHandler{
			onGoAway: func(uri string, timeout time.Duration) {
				received <- goAway{uri, timeout}
			},
		}
		serverHandler, _ := subscribeHandler(t)
		server, client := setup(t, tr, serverHandler, clientHandler)

		require.NoError(t, server.GoAway("https://example.com/moq", 3*time.Second))
		assert.Equal(t, goAway{"https://example.com/moq", 3 * time.Second}, waitForGoAway(t, received))

		sub, err := client.Subscribe(testContext(t), testNamespace, testTrack)
		require.ErrorIs(t, err, &moqtransport.RequestError{Code: moqtransport.RequestErrorCodeGoingAway})
		assert.Nil(t, sub)

		assert.NoError(t, server.Context().Err())
		assert.NoError(t, context.Cause(client.Context()))
	})
}

func TestClientGoAway(t *testing.T) {
	forEachTransport(t, func(t *testing.T, tr transport) {
		received := make(chan goAway, 1)
		serverHandler := &testHandler{
			onGoAway: func(uri string, timeout time.Duration) {
				received <- goAway{uri, timeout}
			},
		}
		server, client := setup(t, tr, serverHandler, nil)

		require.ErrorIs(t, client.GoAway("https://example.com/moq", 0), moqtransport.ErrGoAwayURIFromClient)
		require.NoError(t, client.GoAway("", time.Second))
		assert.Equal(t, goAway{"", time.Second}, waitForGoAway(t, received))

		assert.NoError(t, server.Context().Err())
		assert.NoError(t, client.Context().Err())
	})
}

func TestRequestGoAway(t *testing.T) {
	forEachTransport(t, func(t *testing.T, tr transport) {
		handler, requests := subscribeHandler(t)
		server, client := setup(t, tr, handler, nil)

		received := make(chan goAway, 1)
		sub, err := client.Subscribe(testContext(t), testNamespace, testTrack, moqtransport.WithGoAwayHandler(func(uri string, timeout time.Duration) {
			received <- goAway{uri, timeout}
		}))
		require.NoError(t, err)
		r := waitForRequest(t, requests)

		require.NoError(t, r.GoAway("https://example.com/moq", 500*time.Millisecond))
		assert.Equal(t, goAway{"https://example.com/moq", 500 * time.Millisecond}, waitForGoAway(t, received))

		// The subscription keeps working until the publisher ends it.
		sg, err := r.OpenSubgroup(1, 0, 128)
		require.NoError(t, err)
		writeObject(t, sg, 0, []byte("payload"))
		require.NoError(t, sg.Close())
		o, err := sub.ReadObject(testContext(t))
		require.NoError(t, err)
		assert.Equal(t, []byte("payload"), readPayload(t, o))

		require.NoError(t, r.Close(moqtransport.PublishDoneStatusCodeGoingAway, "migrate"))
		_, err = sub.ReadObject(testContext(t))
		require.ErrorIs(t, err, &moqtransport.PublishDone{StatusCode: moqtransport.PublishDoneStatusCodeGoingAway})

		assert.NoError(t, server.Context().Err())
		assert.NoError(t, client.Context().Err())
	})
}

func TestRequestGoAwayTimeout(t *testing.T) {
	forEachTransport(t, func(t *testing.T, tr transport) {
		handler, requests := subscribeHandler(t)
		server, client := setup(t, tr, handler, nil)

		received := make(chan goAway, 1)
		sub, err := client.Subscribe(testContext(t), testNamespace, testTrack, moqtransport.WithGoAwayHandler(func(uri string, timeout time.Duration) {
			received <- goAway{uri, timeout}
		}))
		require.NoError(t, err)
		r := waitForRequest(t, requests)
		sg, err := r.OpenSubgroup(1, 0, 128)
		require.NoError(t, err)
		writeObject(t, sg, 0, []byte("payload"))
		object, err := sub.ReadObject(testContext(t))
		require.NoError(t, err)
		assert.Equal(t, []byte("payload"), readPayload(t, object))
		require.NoError(t, r.GoAway("", 100*time.Millisecond))
		waitForGoAway(t, received)
		_, err = sub.ReadObject(testContext(t))
		require.ErrorIs(t, err, moqtransport.ErrRequestClosed)
		assert.NoError(t, server.Context().Err())
		assert.NoError(t, context.Cause(client.Context()))
	})
}

func TestRequestGoAwayMigrationOnCurrentSession(t *testing.T) {
	forEachTransport(t, func(t *testing.T, tr transport) {
		handler, requests := subscribeHandler(t)
		server, client := setup(t, tr, handler, nil)
		received := make(chan goAway, 1)
		sub, err := client.Subscribe(testContext(t), testNamespace, testTrack, moqtransport.WithGoAwayHandler(func(uri string, timeout time.Duration) {
			received <- goAway{uri, timeout}
		}))
		require.NoError(t, err)
		old := waitForRequest(t, requests)
		require.NoError(t, old.GoAway("", time.Second))
		assert.Empty(t, waitForGoAway(t, received).uri)
		require.NoError(t, sub.Close())

		next, err := client.Subscribe(testContext(t), testNamespace, testTrack)
		require.NoError(t, err)
		replacement := waitForRequest(t, requests)
		sg, err := replacement.OpenSubgroup(1, 0, 128)
		require.NoError(t, err)
		writeObject(t, sg, 0, []byte("migrated"))
		require.NoError(t, sg.Close())
		object, err := next.ReadObject(testContext(t))
		require.NoError(t, err)
		assert.Equal(t, []byte("migrated"), readPayload(t, object))
		assert.NoError(t, server.Context().Err())
		assert.NoError(t, client.Context().Err())
	})
}

func TestRequestGoAwayTimeoutBeforeResponse(t *testing.T) {
	forEachTransport(t, func(t *testing.T, tr transport) {
		requests := make(chan *moqtransport.IncomingSubscribeRequest, 1)
		handler := &testHandler{onSubscribe: func(r *moqtransport.IncomingSubscribeRequest) {
			requests <- r
		}}
		server, client := setup(t, tr, handler, nil)
		result := make(chan error, 1)
		received := make(chan goAway, 1)
		ctx := testContext(t)
		go func() {
			_, err := client.Subscribe(ctx, testNamespace, testTrack, moqtransport.WithGoAwayHandler(func(uri string, timeout time.Duration) {
				received <- goAway{uri, timeout}
			}))
			result <- err
		}()
		request := waitForRequest(t, requests)
		require.NoError(t, request.GoAway("", 100*time.Millisecond))
		waitForGoAway(t, received)
		select {
		case err := <-result:
			require.ErrorIs(t, err, moqtransport.ErrRequestClosed)
		case <-testContext(t).Done():
			t.Fatal("Subscribe did not return after request timeout")
		}
		assert.NoError(t, context.Cause(server.Context()))
		assert.NoError(t, context.Cause(client.Context()))
	})
}
