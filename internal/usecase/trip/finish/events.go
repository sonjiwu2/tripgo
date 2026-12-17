package finish

import (
	"context"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
)

type WithEvents struct {
	finish  *Usecase
	publish publisher
}

func PublishAfterFinish(finish *Usecase, publish publisher) *WithEvents {
	return &WithEvents{finish: finish, publish: publish}
}

func (u *WithEvents) Finish(ctx context.Context, id string) (domaintrip.Trip, error) {
	item, err := u.finish.Finish(ctx, id)
	if err != nil {
		return domaintrip.Trip{}, err
	}
	u.publish.TripCompleted(ctx, item)
	return item, nil
}
