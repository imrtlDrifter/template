package postgres

import (
	"context"
	"time"

	"github.com/imrtlDrifter/template/internal/infra/postgres/transaction"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type processedCommandsRepository struct {
	pool         *pgxpool.Pool
	queryTimeout time.Duration
}

func NewProcessedCommandsRepository(pool *pgxpool.Pool, queryTimeout time.Duration) *processedCommandsRepository {
	return &processedCommandsRepository{pool: pool, queryTimeout: queryTimeout}
}

func (r *processedCommandsRepository) TryCreate(ctx context.Context, commandID, tripID uuid.UUID) (bool, error) {
	queryCtx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()

	result, err := transaction.GetExecutor(queryCtx, r.pool).Exec(queryCtx, `INSERT INTO processed_commands
		(command_id, trip_id) VALUES ($1, $2) ON CONFLICT (command_id) DO NOTHING`, commandID, tripID)
	return result.RowsAffected() == 1, err
}
