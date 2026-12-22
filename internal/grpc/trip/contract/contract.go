package contract

import (
	"context"
	"time"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	"github.com/sonjiwu2/tripgo/internal/model"
)

//go:generate go tool mockgen -source contract.go -destination ../mocks_test.go -package trip_test

type Creator interface {
	Create(context.Context, model.Draft) (domaintrip.Trip, error)
}

type Getter interface {
	Get(context.Context, string) (domaintrip.Trip, error)
}

type Finisher interface {
	Finish(context.Context, string) (domaintrip.Trip, error)
}

type Saver interface {
	Save(context.Context, string, float64, float64, time.Time) (domaintrip.Point, error)
}

type Waiting interface {
	Forget(context.Context, string)
}

type Reader interface {
	List(context.Context, string) ([]domaintrip.Point, error)
}
