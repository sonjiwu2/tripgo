package watch

import (
	"context"
	"time"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
)

type saver interface {
	Save(context.Context, string, float64, float64, time.Time) (domaintrip.Point, error)
}

type Saver struct {
	next saver
	live *Hub
}

func Notify(next saver, live *Hub) Saver {
	return Saver{next: next, live: live}
}

func (s Saver) Save(ctx context.Context, tripID string, lat, lon float64, recorded time.Time) (domaintrip.Point, error) {
	item, err := s.next.Save(ctx, tripID, lat, lon, recorded)
	if err != nil {
		return domaintrip.Point{}, err
	}
	s.live.Publish(item)
	return item, nil
}

type finisher interface {
	Finish(context.Context, string) (domaintrip.Trip, error)
}

type Finisher struct {
	next finisher
	live *Hub
}

func AfterFinish(next finisher, live *Hub) Finisher {
	return Finisher{next: next, live: live}
}

func (f Finisher) Finish(ctx context.Context, id string) (domaintrip.Trip, error) {
	item, err := f.next.Finish(ctx, id)
	if err != nil {
		return domaintrip.Trip{}, err
	}
	f.live.CloseTrip(id)
	return item, nil
}
