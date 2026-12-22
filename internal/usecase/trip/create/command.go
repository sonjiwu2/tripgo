package create

import (
	"context"

	"github.com/sonjiwu2/tripgo/internal/model"
)

type CommandUsecase struct {
	trips *Usecase
	inbox inbox
}

func ForCommands(trips *Usecase, inbox inbox) *CommandUsecase {
	return &CommandUsecase{trips: trips, inbox: inbox}
}

func (u *CommandUsecase) CreateCommand(ctx context.Context, commandID string, draft model.Draft) (bool, error) {
	item, err := newTrip(draft)
	if err != nil {
		return false, err
	}

	var inserted bool
	err = u.trips.tx.Do(ctx, func(ctx context.Context) error {
		var err error
		inserted, err = u.inbox.RememberCommand(ctx, commandID, item.ID)
		if err != nil || !inserted {
			return err
		}
		return u.trips.repo.Save(ctx, item)
	})
	if err != nil {
		return false, err
	}
	if inserted {
		u.trips.recordCreated(ctx, item.ID)
	}
	return inserted, nil
}
