package convert

import (
	"math"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/domainerrors"
	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func UUID(field, value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, &domainerrors.ValidationError{Field: field, Message: "must be a non-empty UUID"}
	}
	return id, nil
}

func Coordinates(field string, point *tripv1.Coordinates) (models.Coordinates, error) {
	if point == nil {
		return models.Coordinates{}, &domainerrors.ValidationError{Field: field, Message: "is required"}
	}
	if math.IsNaN(point.GetLatitude()) || math.IsNaN(point.GetLongitude()) {
		return models.Coordinates{}, &domainerrors.ValidationError{Field: field, Message: "must contain valid coordinates"}
	}
	return models.Coordinates{Latitude: point.GetLatitude(), Longitude: point.GetLongitude()}, nil
}

func Time(field string, stamp *timestamppb.Timestamp) (time.Time, error) {
	if stamp == nil {
		return time.Time{}, nil
	}
	if err := stamp.CheckValid(); err != nil {
		return time.Time{}, &domainerrors.ValidationError{Field: field, Message: "must be a valid timestamp"}
	}
	return stamp.AsTime(), nil
}

func Trip(trip *models.Trip) *tripv1.Trip {
	if trip == nil {
		return nil
	}

	result := &tripv1.Trip{
		Id: trip.ID.String(), UserId: trip.UserID.String(), DriverId: trip.DriverID.String(),
		StartPoint: point(trip.StartPoint), EndPoint: point(trip.EndPoint), Price: trip.Price,
		StartedAt: timestamp(trip.StartedAt),
	}
	if trip.FinishedAt != nil {
		result.FinishedAt = timestamp(*trip.FinishedAt)
	}
	if trip.LastPositionAt != nil {
		result.LastPositionAt = timestamp(*trip.LastPositionAt)
	}
	switch trip.Status {
	case models.TripStatusActive:
		result.Status = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case models.TripStatusCompleted:
		result.Status = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}
	return result
}

func Position(position models.TripPosition) *tripv1.Position {
	return &tripv1.Position{
		Id: position.ID, TripId: position.TripID.String(),
		Coordinates: point(position.Coordinates), RecordedAt: timestamp(position.RecordedAt),
	}
}

func point(point models.Coordinates) *tripv1.Coordinates {
	return &tripv1.Coordinates{Latitude: point.Latitude, Longitude: point.Longitude}
}

func timestamp(at time.Time) *timestamppb.Timestamp {
	if at.IsZero() {
		return nil
	}
	return timestamppb.New(at)
}
