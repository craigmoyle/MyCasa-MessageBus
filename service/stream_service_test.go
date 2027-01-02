package service

import (
	"testing"
	"time"

	"github.com/IceWhaleTech/CasaOS-MessageBus/model"
)

func TestStreamService(t *testing.T) {
	s := NewStreamService()
	slow, fast := s.Subscribe(), s.Subscribe()

	// same bytes socket.io produced for a model.Event: Go field names, `uuid` tagged, HTML escaped
	s.Publish(model.Event{SourceID: "s", Name: "n", Properties: map[string]string{"k": "<v>"}, Timestamp: 7, UUID: "u"})
	want := `{"ID":0,"SourceID":"s","Name":"n","Properties":{"k":"\u003cv\u003e"},"Timestamp":7,"uuid":"u"}`
	if got := string(<-fast); got != want {
		t.Fatalf("got %s want %s", got, want)
	}

	// a client that never reads loses messages but never blocks the publisher or other clients
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 10*streamBufferSize; i++ {
			s.Publish(model.Action{Name: "a"})
			<-fast
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("publisher blocked by a slow client")
	}
	if len(slow) != streamBufferSize {
		t.Fatalf("slow client buffered %d", len(slow))
	}

	s.Unsubscribe(slow)
	s.Unsubscribe(slow) // twice is harmless
	s.Close()
	s.Unsubscribe(fast) // after Close too
	s.Publish(model.Event{})
	if _, ok := <-fast; ok {
		t.Fatal("Close did not close the client channel")
	}
	if _, ok := <-s.Subscribe(); ok {
		t.Fatal("Subscribe after Close must return a closed channel")
	}
}
