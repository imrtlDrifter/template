package server

import (
	"context"
	"errors"
	"fmt"
	"net"

	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
)

type GRPCServer struct {
	server *grpc.Server
	health *health.Server
	addr   string
}

func NewGRPCServer(addr string, trips tripv1.TripServiceServer, options ...grpc.ServerOption) *GRPCServer {
	instance := grpc.NewServer(options...)
	check := health.NewServer()
	check.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	tripv1.RegisterTripServiceServer(instance, trips)
	healthv1.RegisterHealthServer(instance, check)
	reflection.Register(instance)
	return &GRPCServer{server: instance, health: check, addr: addr}
}

func (s *GRPCServer) Run(ctx context.Context) error {
	var listen net.ListenConfig
	listener, err := listen.Listen(ctx, "tcp", s.addr)
	if err != nil {
		return fmt.Errorf("listen gRPC: %w", err)
	}

	if err := s.server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("serve gRPC: %w", err)
	}
	return nil
}

func (s *GRPCServer) Stop(ctx context.Context) error {
	s.health.Shutdown()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.server.GracefulStop()
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.server.Stop()
		return ctx.Err()
	}
}
