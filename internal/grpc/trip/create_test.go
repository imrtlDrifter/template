package trip

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/domainerrors"
	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/create"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestCreateTripHandler(t *testing.T) {
	id := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	command := &models.CreateTripCommand{
		UserID:     uuid.MustParse("00000000-0000-4000-8000-000000000002"),
		DriverID:   uuid.MustParse("00000000-0000-4000-8000-000000000003"),
		StartPoint: models.Coordinates{Latitude: 59, Longitude: 30},
		EndPoint:   models.Coordinates{Latitude: 60, Longitude: 31},
		Price:      500,
	}
	startedAt := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	saved := &models.Trip{
		ID: id, UserID: command.UserID, DriverID: command.DriverID,
		StartPoint: command.StartPoint, EndPoint: command.EndPoint,
		Price: command.Price, StartedAt: startedAt, Status: models.TripStatusActive,
	}
	request := &tripv1.CreateTripRequest{
		UserId: command.UserID.String(), DriverId: command.DriverID.String(),
		StartPoint: &tripv1.Coordinates{Latitude: 59, Longitude: 30},
		EndPoint:   &tripv1.Coordinates{Latitude: 60, Longitude: 31},
		Price:      500,
	}
	want := &tripv1.Trip{
		Id: id.String(), UserId: request.GetUserId(), DriverId: request.GetDriverId(),
		StartPoint: request.GetStartPoint(), EndPoint: request.GetEndPoint(),
		Price: request.GetPrice(), StartedAt: timestamppb.New(startedAt),
		Status: tripv1.TripStatus_TRIP_STATUS_ACTIVE,
	}
	unavailable := errors.New("private database details")

	tests := []struct {
		change     func(*tripv1.CreateTripRequest)
		serviceErr error
		name       string
		message    string
		code       codes.Code
	}{
		{name: "returns created trip", code: codes.OK},
		{
			name: "invalid driver UUID", code: codes.InvalidArgument,
			change:  func(req *tripv1.CreateTripRequest) { req.DriverId = "bad-id" },
			message: "driver_id",
		},
		{
			name: "missing end point", code: codes.InvalidArgument,
			change:  func(req *tripv1.CreateTripRequest) { req.EndPoint = nil },
			message: "end_point",
		},
		{
			name: "driver already has an active trip", code: codes.AlreadyExists,
			serviceErr: fmt.Errorf("create: %w", domainerrors.ErrDriverBusy),
			message:    domainerrors.ErrDriverBusy.Error(),
		},
		{
			name: "hides internal error details", code: codes.Internal,
			serviceErr: unavailable, message: "internal error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			service := NewMocktripCreator(gomock.NewController(t))
			req := proto.CloneOf(request)
			switch {
			case tt.change != nil:
				tt.change(req)
			case tt.serviceErr != nil:
				service.EXPECT().Create(ctx, command, nil).Return(nil, false, tt.serviceErr)
			default:
				service.EXPECT().Create(ctx, command, nil).Return(saved, true, nil)
			}

			got, err := create.NewHandler(service).CreateTrip(ctx, req)

			checkCode(t, "CreateTrip", err, tt.code)
			if tt.code == codes.OK {
				if !proto.Equal(want, got) {
					t.Errorf("CreateTrip() = %v, want %v", got, want)
				}
				return
			}
			if got != nil {
				t.Errorf("CreateTrip() = %v, want nil", got)
			}
			message := status.Convert(err).Message()
			if !strings.Contains(message, tt.message) {
				t.Errorf("CreateTrip() error message = %q, want %q", message, tt.message)
			}
		})
	}
}
