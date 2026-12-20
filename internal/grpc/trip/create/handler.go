package create

import (
	"context"

	"github.com/imrtlDrifter/template/internal/domain/models"
	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/convert"
	"github.com/imrtlDrifter/template/internal/grpc/trip/domainerror"
)

type Handler struct {
	tripService tripCreator
}

func NewHandler(tripService tripCreator) *Handler {
	return &Handler{tripService: tripService}
}

func (h *Handler) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	command, err := fromRequest(req)
	if err != nil {
		return nil, domainerror.From(err)
	}
	trip, _, err := h.tripService.Create(ctx, command, nil)
	if err != nil {
		return nil, domainerror.From(err)
	}
	return convert.Trip(trip), nil
}

func fromRequest(req *tripv1.CreateTripRequest) (*models.CreateTripCommand, error) {
	userID, err := convert.UUID("user_id", req.GetUserId())
	if err != nil {
		return nil, err
	}
	driverID, err := convert.UUID("driver_id", req.GetDriverId())
	if err != nil {
		return nil, err
	}
	start, err := convert.Coordinates("start_point", req.GetStartPoint())
	if err != nil {
		return nil, err
	}
	end, err := convert.Coordinates("end_point", req.GetEndPoint())
	if err != nil {
		return nil, err
	}
	return &models.CreateTripCommand{UserID: userID, DriverID: driverID, StartPoint: start, EndPoint: end, Price: req.GetPrice()}, nil
}
