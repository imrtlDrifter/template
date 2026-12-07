package get

import (
	"context"

	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
)

//go:generate go tool mockgen -source ${GOFILE} -destination ../mocks_get_test.go -package trip
type tripGetter interface {
	GetByID(ctx context.Context, id uuid.UUID) (*models.Trip, error)
}
