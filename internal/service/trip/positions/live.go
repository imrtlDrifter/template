package positions

import (
	"context"

	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
)

type tripFinisher interface {
	Finish(ctx context.Context, id uuid.UUID) (*models.Trip, error)
}

type Live struct {
	*TripService
	finisher tripFinisher
	feed     *Feed
}

func NewLive(positions *TripService, finisher tripFinisher, feed *Feed) *Live {
	return &Live{TripService: positions, finisher: finisher, feed: feed}
}

func (l *Live) Create(ctx context.Context, position *models.TripPosition) error {
	unlock, err := l.feed.lockWrite(ctx, position.TripID)
	if err != nil {
		return err
	}
	defer unlock()
	if err := l.TripService.Create(ctx, position); err != nil {
		return err
	}
	l.feed.Publish(*position)
	return nil
}

func (l *Live) Finish(ctx context.Context, id uuid.UUID) (*models.Trip, error) {
	unlock, err := l.feed.lockWrite(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return l.finisher.Finish(ctx, id)
}
