package positions

import (
	"context"

	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/domainerrors"
	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/convert"
	"github.com/imrtlDrifter/template/internal/grpc/trip/domainerror"
)

type Handler struct {
	tripService positionService
}

func NewHandler(tripService positionService) *Handler {
	return &Handler{tripService: tripService}
}

func (h *Handler) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	position, err := fromRequest(req)
	if err != nil {
		return nil, domainerror.From(err)
	}
	if err := h.tripService.Create(ctx, position); err != nil {
		return nil, domainerror.From(err)
	}
	return convert.Position(*position), nil
}

func fromRequest(req *tripv1.AddPositionRequest) (*models.TripPosition, error) {
	id, err := convert.UUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, err
	}
	point, err := convert.Coordinates("coordinates", req.GetCoordinates())
	if err != nil {
		return nil, err
	}
	if req.GetRecordedAt() == nil {
		return nil, &domainerrors.ValidationError{Field: "recorded_at", Message: "is required"}
	}
	recordedAt, err := convert.Time("recorded_at", req.GetRecordedAt())
	if err != nil {
		return nil, err
	}
	return &models.TripPosition{TripID: id, Coordinates: point, RecordedAt: recordedAt}, nil
}
