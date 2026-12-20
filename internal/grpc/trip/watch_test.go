package trip

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"
	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/watch"
	"github.com/imrtlDrifter/template/internal/service/trip/positions"

	"github.com/google/uuid"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

func TestWatchTripPositions(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	id := uuid.New()
	getter := NewMocktripGetter(gomock.NewController(t))
	getter.EXPECT().GetByID(gomock.Any(), id).Return(&models.Trip{ID: id, Status: models.TripStatusActive}, nil).Times(3)
	feed := positions.NewFeed()
	listener, stop := startWatchServer(t, watch.NewHandler(getter, feed))
	defer stop()

	fast := watchClient(t, listener)
	defer fast.Close()
	slow := watchClient(t, listener)
	defer slow.Close()

	pointsA := startWatch(t, ctx, fast, id)
	pointsB := startWatch(t, ctx, fast, id)
	slowPoints := startWatch(t, ctx, slow, id)

	point := models.TripPosition{TripID: id, RecordedAt: time.Now().UTC(), Coordinates: models.Coordinates{Latitude: 30, Longitude: 40}}
	for n := int64(1); n <= 2000; n++ {
		point.ID = n
		feed.Publish(point)
		checkPosition(t, pointsA, n)
		checkPosition(t, pointsB, n)
	}
	for {
		if _, err := slowPoints.Recv(); err != nil {
			checkCode(t, "slow WatchTripPositions", err, codes.ResourceExhausted)
			break
		}
	}
	feed.Complete(id)
	checkClosed(t, pointsA)
	checkClosed(t, pointsB)
}

func TestWatchStopsOnCancellationAndShutdown(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	clientCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	id := uuid.New()
	getter := NewMocktripGetter(gomock.NewController(t))
	getter.EXPECT().GetByID(gomock.Any(), id).Return(&models.Trip{ID: id, Status: models.TripStatusActive}, nil).Times(2)
	feed := positions.NewFeed()
	listener, stop := startWatchServer(t, watch.NewHandler(getter, feed))
	defer stop()
	client := watchClient(t, listener)
	defer client.Close()

	disconnected := startWatch(t, clientCtx, client, id)
	stopped := startWatch(t, ctx, client, id)
	disconnect()
	_, err := disconnected.Recv()
	checkCode(t, "WatchTripPositions", err, codes.Canceled)
	feed.Close()
	checkClosed(t, stopped)
}

func startWatchServer(t *testing.T, handler *watch.Handler) (*bufconn.Listener, func()) {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	tripv1.RegisterTripServiceServer(server, NewServer(nil, nil, nil, nil, handler))
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Error(err)
		}
	}()
	return listener, func() {
		server.Stop()
		<-stopped
	}
}

func watchClient(t *testing.T, listener *bufconn.Listener) *grpc.ClientConn {
	t.Helper()
	connection, err := grpc.NewClient("passthrough:///watch",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStaticStreamWindowSize(64<<10), grpc.WithStaticConnWindowSize(1<<20),
	)
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

func startWatch(t *testing.T, ctx context.Context, conn *grpc.ClientConn, id uuid.UUID) tripv1.TripService_WatchTripPositionsClient {
	t.Helper()
	stream, err := tripv1.NewTripServiceClient(conn).WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: id.String()})
	if err != nil {
		t.Fatal(err)
	}
	if _, headerErr := stream.Header(); headerErr != nil {
		t.Fatal(headerErr)
	}
	return stream
}

func checkPosition(t *testing.T, stream tripv1.TripService_WatchTripPositionsClient, id int64) {
	t.Helper()
	point, err := stream.Recv()
	if err != nil || point.GetId() != id {
		t.Fatalf("position = %v, err = %v, want ID %d", point, err, id)
	}
}

func checkClosed(t *testing.T, stream tripv1.TripService_WatchTripPositionsClient) {
	t.Helper()
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("watch did not close: %v", err)
	}
}
