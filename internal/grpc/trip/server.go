package trip

import (
	"context"

	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/create"
	"github.com/imrtlDrifter/template/internal/grpc/trip/finish"
	"github.com/imrtlDrifter/template/internal/grpc/trip/get"
	"github.com/imrtlDrifter/template/internal/grpc/trip/positions"
	"github.com/imrtlDrifter/template/internal/grpc/trip/watch"
)

type Server struct {
	tripv1.UnimplementedTripServiceServer
	create    *create.Handler
	get       *get.Handler
	finish    *finish.Handler
	positions *positions.Handler
	watch     *watch.Handler
}

func NewServer(create *create.Handler, get *get.Handler, finish *finish.Handler, positions *positions.Handler, watch *watch.Handler) *Server {
	return &Server{create: create, get: get, finish: finish, positions: positions, watch: watch}
}

func (s *Server) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	return s.create.CreateTrip(ctx, req)
}

func (s *Server) GetTrip(ctx context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	return s.get.GetTrip(ctx, req)
}

func (s *Server) FinishTrip(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	return s.finish.FinishTrip(ctx, req)
}

func (s *Server) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	return s.positions.AddPosition(ctx, req)
}

func (s *Server) ListPositions(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	return s.positions.ListPositions(ctx, req)
}

func (s *Server) WatchTripPositions(req *tripv1.WatchTripPositionsRequest, stream tripv1.TripService_WatchTripPositionsServer) error {
	return s.watch.WatchTripPositions(req, stream)
}
