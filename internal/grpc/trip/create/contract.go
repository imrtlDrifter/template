package create

import (
	"context"

	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
)

//go:generate go tool mockgen -source ${GOFILE} -destination ../mocks_create_test.go -package trip
type tripCreator interface {
	Create(ctx context.Context, req *models.CreateTripCommand, idempotencyKey *uuid.UUID) (*models.Trip, bool, error)
}
