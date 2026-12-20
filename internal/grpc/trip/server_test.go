package trip

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/domainerrors"
	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/create"
	"github.com/imrtlDrifter/template/internal/grpc/trip/finish"
	"github.com/imrtlDrifter/template/internal/grpc/trip/get"
	"github.com/imrtlDrifter/template/internal/grpc/trip/positions"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestTripMethods(t *testing.T) {
	id := uuid.New()
	user := uuid.New()
	driver := uuid.New()
	now := time.Now().UTC()
	position := models.TripPosition{TripID: id, ID: 18, RecordedAt: now, Coordinates: models.Coordinates{Latitude: 30}}
	trip := &models.Trip{ID: id, UserID: user, DriverID: driver, StartedAt: now, Price: 100, Status: models.TripStatusActive}

	for _, test := range []struct {
		err  error
		code codes.Code
	}{
		{code: codes.OK},
		{code: codes.InvalidArgument, err: &domainerrors.ValidationError{Field: "test", Message: "invalid"}},
		{code: codes.NotFound, err: domainerrors.ErrTripNotFound},
		{code: codes.FailedPrecondition, err: domainerrors.ErrTripCompleted},
		{code: codes.AlreadyExists, err: domainerrors.ErrDriverBusy},
		{code: codes.Internal, err: errors.New("private database details")},
	} {
		t.Run(test.code.String(), func(t *testing.T) {
			ctx := t.Context()
			ctrl := gomock.NewController(t)
			creator := NewMocktripCreator(ctrl)
			getter := NewMocktripGetter(ctrl)
			finisher := NewMocktripFinisher(ctrl)
			points := NewMockpositionService(ctrl)
			server := NewServer(create.NewHandler(creator), get.NewHandler(getter), finish.NewHandler(finisher), positions.NewHandler(points), nil)

			useCaseErr := test.err
			if test.err != nil {
				useCaseErr = fmt.Errorf("operation: %w", test.err)
			}
			creator.EXPECT().Create(ctx, &models.CreateTripCommand{UserID: user, DriverID: driver, Price: trip.Price}, nil).Return(trip, test.err == nil, useCaseErr)
			getter.EXPECT().GetByID(ctx, id).Return(trip, useCaseErr)
			finisher.EXPECT().Finish(ctx, id).Return(trip, useCaseErr)
			points.EXPECT().Create(ctx, &models.TripPosition{TripID: id, Coordinates: position.Coordinates, RecordedAt: now}).DoAndReturn(func(_ context.Context, saved *models.TripPosition) error {
				saved.ID = position.ID
				return useCaseErr
			})
			points.EXPECT().List(ctx, id).Return([]models.TripPosition{position}, useCaseErr)

			created, err := server.CreateTrip(ctx, &tripv1.CreateTripRequest{UserId: user.String(), DriverId: driver.String(), StartPoint: &tripv1.Coordinates{}, EndPoint: &tripv1.Coordinates{}, Price: trip.Price})
			checkCode(t, "CreateTrip", err, test.code)
			got, err := server.GetTrip(ctx, &tripv1.GetTripRequest{TripId: id.String()})
			checkCode(t, "GetTrip", err, test.code)
			finished, err := server.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: id.String()})
			checkCode(t, "FinishTrip", err, test.code)
			saved, err := server.AddPosition(ctx, &tripv1.AddPositionRequest{TripId: id.String(), Coordinates: &tripv1.Coordinates{Latitude: position.Coordinates.Latitude}, RecordedAt: timestamppb.New(now)})
			checkCode(t, "AddPosition", err, test.code)
			listed, err := server.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: id.String(), From: timestamppb.New(now), To: timestamppb.New(now), Limit: 1})
			checkCode(t, "ListPositions", err, test.code)
			if test.err == nil {
				if created.GetId() != id.String() || got.GetDriverId() != driver.String() || finished.GetPrice() != trip.Price {
					t.Fatal("trip fields were lost in conversion")
				}
				if saved.GetId() != position.ID || len(listed.GetPositions()) != 1 || listed.GetPositions()[0].GetTripId() != id.String() {
					t.Fatal("position fields were lost in conversion")
				}
			}
		})
	}
}

func TestNilRequests(t *testing.T) {
	server := NewServer(create.NewHandler(nil), get.NewHandler(nil), finish.NewHandler(nil), positions.NewHandler(nil), nil)
	ctx := t.Context()
	_, err := server.CreateTrip(ctx, nil)
	checkCode(t, "CreateTrip", err, codes.InvalidArgument)
	_, err = server.GetTrip(ctx, nil)
	checkCode(t, "GetTrip", err, codes.InvalidArgument)
	_, err = server.FinishTrip(ctx, nil)
	checkCode(t, "FinishTrip", err, codes.InvalidArgument)
	_, err = server.AddPosition(ctx, nil)
	checkCode(t, "AddPosition", err, codes.InvalidArgument)
	_, err = server.ListPositions(ctx, nil)
	checkCode(t, "ListPositions", err, codes.InvalidArgument)
}

func checkCode(t *testing.T, method string, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Fatalf("%s returned %v, want %s", method, err, code)
	}
	if code == codes.Internal && status.Convert(err).Message() != "internal error" {
		t.Fatalf("%s exposed internal details: %v", method, err)
	}
}
