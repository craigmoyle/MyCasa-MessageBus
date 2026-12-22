package service

import (
	"testing"
	"time"

	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/IceWhaleTech/CasaOS-MessageBus/model"
	"github.com/IceWhaleTech/CasaOS-MessageBus/repository"
)

// Unsubscribing a subscriber that is not first in line used to lock the global mutex twice and
// hang the whole bus (every later Subscribe/Unsubscribe blocked forever).
func TestUnsubscribeSecondSubscriberDoesNotDeadlock(t *testing.T) {
	logger.LogInitConsoleOnly()

	repo, err := repository.NewDatabaseRepositoryInMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	typeService := NewEventTypeService(&repo)
	if _, err := typeService.RegisterEventType(model.EventType{SourceID: "Foo", Name: "Bar"}); err != nil {
		t.Fatal(err)
	}
	ws := NewEventServiceWS(typeService)
	ws.subscriberChannels = map[string]map[string][]chan model.Event{}

	first, err := ws.Subscribe("Foo", []string{"Bar"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := ws.Subscribe("Foo", []string{"Bar"})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = ws.Unsubscribe("Foo", "Bar", second)
		_ = ws.Unsubscribe("Foo", "Bar", first)
		if _, err := ws.Subscribe("Foo", []string{"Bar"}); err != nil { // needs the mutex again
			t.Error(err)
		}
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock: Unsubscribe still holds the global mutex")
	}

	if n := len(ws.subscriberChannels["Foo"]["Bar"]); n != 1 {
		t.Fatalf("expected 1 subscriber left, got %d", n)
	}
}
