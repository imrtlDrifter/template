package get

import (
	"context"

	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/convert"
	"github.com/imrtlDrifter/template/internal/grpc/trip/domainerror"
)

type Handler struct {
	tripService tripGetter
}

func NewHandler(tripService tripGetter) *Handler {
	return &Handler{tripService: tripService}
}

func (h *Handler) GetTrip(ctx context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	id, err := convert.UUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.From(err)
	}
	trip, err := h.tripService.GetByID(ctx, id)
	if err != nil {
		return nil, domainerror.From(err)
	}
	return convert.Trip(trip), nil
}
