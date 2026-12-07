package convert

import (
	"testing"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"
	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestTimeAndStatusConversion(t *testing.T) {
	id := uuid.New()
	zero := time.Time{}
	if Trip(nil) != nil {
		t.Fatal("nil trip returned a message")
	}
	empty := Trip(&models.Trip{LastPositionAt: &zero})
	if empty.GetStartedAt() != nil || empty.GetFinishedAt() != nil || empty.GetLastPositionAt() != nil || empty.GetStatus() != tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED {
		t.Fatalf("unexpected zero trip: %v", empty)
	}

	at := time.Date(2026, 12, 7, 9, 0, 0, 10, time.FixedZone("MSK", 3*60*60))
	trip := Trip(&models.Trip{ID: id, StartedAt: at, FinishedAt: &at, LastPositionAt: &at, Status: models.TripStatusCompleted})
	for _, stamp := range []*timestamppb.Timestamp{trip.GetStartedAt(), trip.GetFinishedAt(), trip.GetLastPositionAt()} {
		if got, err := Time("time", stamp); err != nil || !got.Equal(at) || got.Location() != time.UTC {
			t.Fatalf("time = %v, err = %v", got, err)
		}
	}
	if trip.GetId() != id.String() || trip.GetStatus() != tripv1.TripStatus_TRIP_STATUS_COMPLETED {
		t.Fatalf("unexpected trip: %v", trip)
	}
	if got, err := Time("time", nil); err != nil || !got.IsZero() {
		t.Fatalf("nil time converted to %v, %v", got, err)
	}
	if _, err := Time("time", &timestamppb.Timestamp{Nanos: -1}); err == nil {
		t.Fatal("invalid protobuf timestamp was accepted")
	}
	if _, err := Coordinates("coordinates", nil); err == nil {
		t.Fatal("nil coordinates were accepted")
	}
	if Position(models.TripPosition{}).GetRecordedAt() != nil {
		t.Fatal("zero recorded_at returned a timestamp")
	}
}
