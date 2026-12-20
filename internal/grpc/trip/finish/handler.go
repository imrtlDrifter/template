package finish

import (
	"context"

	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/convert"
	"github.com/imrtlDrifter/template/internal/grpc/trip/domainerror"
)

type Handler struct {
	tripService tripFinisher
}

func NewHandler(tripService tripFinisher) *Handler {
	return &Handler{tripService: tripService}
}

func (h *Handler) FinishTrip(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	id, err := convert.UUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.From(err)
	}
	trip, err := h.tripService.Finish(ctx, id)
	if err != nil {
		return nil, domainerror.From(err)
	}
	return convert.Trip(trip), nil
}
