package positions

import (
	"context"

	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
)

//go:generate go tool mockgen -source ${GOFILE} -destination ../mocks_positions_test.go -package trip
type positionService interface {
	Create(ctx context.Context, position *models.TripPosition) error
	List(ctx context.Context, tripID uuid.UUID) ([]models.TripPosition, error)
}
