package watch

import (
	"sync"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
)

const subscriberBuffer = 8

type Hub struct {
	mu    sync.Mutex
	trips map[string]map[*sub]struct{}
	down  bool
}

type sub struct {
	points   chan domaintrip.Point
	stop     chan struct{}
	closed   bool
	finished bool
}

func New() *Hub {
	return &Hub{
		trips: map[string]map[*sub]struct{}{},
	}
}

func (h *Hub) Subscribe(tripID string) (<-chan domaintrip.Point, <-chan struct{}, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := &sub{points: make(chan domaintrip.Point, subscriberBuffer), stop: make(chan struct{})}
	if h.down {
		s.kill()
		return s.points, s.stop, func() {}
	}
	if h.trips[tripID] == nil {
		h.trips[tripID] = map[*sub]struct{}{}
	}
	h.trips[tripID][s] = struct{}{}
	return s.points, s.stop, func() { h.leave(tripID, s) }
}

func (h *Hub) Publish(point domaintrip.Point) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.down {
		return false
	}
	sent := false
	for s := range h.trips[point.TripID] {
		if s.finished {
			continue
		}
		select {
		case s.points <- point:
			sent = true
		default:
			s.kill()
			delete(h.trips[point.TripID], s)
		}
	}
	return sent
}

func (h *Hub) CloseTrip(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.trips[id] {
		if !s.finished {
			s.finished = true
			close(s.points)
		}
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.down = true
	for id, subs := range h.trips {
		for s := range subs {
			s.kill()
		}
		delete(h.trips, id)
	}
}

func (h *Hub) leave(tripID string, s *sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.trips[tripID], s)
	if len(h.trips[tripID]) == 0 {
		delete(h.trips, tripID)
	}
	s.kill()
}

func (s *sub) kill() {
	if s.closed {
		return
	}
	s.closed = true
	close(s.stop)
}
