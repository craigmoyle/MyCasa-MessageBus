package service

import (
	"encoding/json"
	"sync"

	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"go.uber.org/zap"
)

// messages a slow client may fall behind before it starts losing them
const streamBufferSize = 64

// StreamService fans every event and action out to all stream clients.
type StreamService struct {
	mutex   sync.Mutex
	clients map[chan []byte]struct{}
	closed  bool
}

func NewStreamService() *StreamService {
	return &StreamService{clients: map[chan []byte]struct{}{}}
}

// Publish never blocks: a client whose buffer is full misses the message.
func (s *StreamService) Publish(message interface{}) {
	data, err := json.Marshal(message)
	if err != nil {
		logger.Error("error when marshalling a stream message", zap.Error(err))
		return
	}

	s.mutex.Lock()
	defer s.mutex.Unlock()

	for c := range s.clients {
		select {
		case c <- data:
		default:
		}
	}
}

// Subscribe returns a channel that is closed by Unsubscribe or Close.
func (s *StreamService) Subscribe() chan []byte {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	c := make(chan []byte, streamBufferSize)
	if s.closed {
		close(c)
	} else {
		s.clients[c] = struct{}{}
	}
	return c
}

func (s *StreamService) Unsubscribe(c chan []byte) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, ok := s.clients[c]; ok {
		delete(s.clients, c)
		close(c)
	}
}

func (s *StreamService) Close() {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	for c := range s.clients {
		delete(s.clients, c)
		close(c)
	}
	s.closed = true
}
