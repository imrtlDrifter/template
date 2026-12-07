package create

import (
	"context"
	"fmt"

	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
)

type processedCommandsRepository interface {
	TryCreate(ctx context.Context, commandID, tripID uuid.UUID) (bool, error)
}

type CommandService struct {
	trips *TripService
	inbox processedCommandsRepository
}

func NewCommandService(trips *TripService, inbox processedCommandsRepository) *CommandService {
	return &CommandService{trips: trips, inbox: inbox}
}

func (s *CommandService) CreateFromCommand(ctx context.Context, commandID uuid.UUID, req *models.CreateTripCommand) (bool, error) {
	trip, err := newTrip(req)
	if err != nil {
		return false, err
	}

	created := false
	txErr := s.trips.txManager.Do(ctx, func(ctx context.Context) error {
		reserved, reserveErr := s.inbox.TryCreate(ctx, commandID, trip.ID)
		if reserveErr != nil {
			return fmt.Errorf("reserve command ID: %w", reserveErr)
		}
		if !reserved {
			return nil
		}
		if err := s.trips.save(ctx, trip); err != nil {
			return err
		}
		created = true
		return nil
	})
	if txErr != nil {
		return false, s.trips.transactionError(txErr)
	}
	if created {
		s.trips.events.Created(ctx, trip)
	}
	return created, nil
}
