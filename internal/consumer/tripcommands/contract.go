package tripcommands

import (
	"context"

	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
)

//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}
type (
	tripCreator interface {
		CreateFromCommand(ctx context.Context, commandID uuid.UUID, req *models.CreateTripCommand) (bool, error)
	}

	writer interface {
		Write(ctx context.Context, record *kgo.Record) error
	}

	consumerLogger interface {
		ErrorContext(ctx context.Context, err error, msg string, extra ...any)
		WarnContext(ctx context.Context, err error, msg string, extra ...any)
	}
)
