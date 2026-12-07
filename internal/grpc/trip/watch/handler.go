package watch

import (
	"context"
	"errors"

	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/domainerrors"
	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/convert"
	"github.com/imrtlDrifter/template/internal/grpc/trip/domainerror"
	"github.com/imrtlDrifter/template/internal/service/trip/positions"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type tripService interface {
	GetByID(ctx context.Context, id uuid.UUID) (*models.Trip, error)
}

type Handler struct {
	trips tripService
	feed  *positions.Feed
}

func NewHandler(trips tripService, feed *positions.Feed) *Handler {
	return &Handler{trips: trips, feed: feed}
}

func (h *Handler) WatchTripPositions(req *tripv1.WatchTripPositionsRequest, stream tripv1.TripService_WatchTripPositionsServer) error {
	ctx := stream.Context()
	id, err := convert.UUID("trip_id", req.GetTripId())
	if err != nil {
		return domainerror.From(err)
	}
	sub, unsubscribe, err := h.feed.Subscribe(id)
	if err != nil {
		return status.Error(codes.Unavailable, err.Error())
	}
	defer unsubscribe()

	trip, err := h.trips.GetByID(ctx, id)
	if err != nil {
		return domainerror.From(err)
	}
	if trip.Status != models.TripStatusActive {
		return domainerror.From(domainerrors.ErrTripCompleted)
	}

	if headerErr := stream.SendHeader(nil); headerErr != nil {
		return headerErr
	}
	sent := make(chan error, 1)
	go func() { sent <- sendPositions(ctx, stream, sub) }()
	select {
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	case <-sub.Done():
	case err = <-sent:
	}
	if errors.Is(sub.Err(), positions.ErrSlowSubscriber) {
		return status.Error(codes.ResourceExhausted, sub.Err().Error())
	}
	return err
}

func sendPositions(ctx context.Context, stream tripv1.TripService_WatchTripPositionsServer, sub *positions.Subscription) error {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-sub.Done():
			return nil
		case position := <-sub.Positions():
			if err := stream.Send(convert.Position(position)); err != nil {
				return err
			}
		}
	}
	return status.FromContextError(ctx.Err()).Err()
}
