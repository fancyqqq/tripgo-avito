package processedcommands

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/fancyqqq/tripgo-avito/internal/infra/postgres/transaction"
)

type Repository struct {
	pool    *pgxpool.Pool
	timeout time.Duration
}

func New(pool *pgxpool.Pool, timeout time.Duration) *Repository {
	return &Repository{pool: pool, timeout: timeout}
}

func (r *Repository) Claim(ctx context.Context, commandID, tripID uuid.UUID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	tag, err := transaction.GetQuerier(ctx, r.pool).Exec(ctx,
		"INSERT INTO processed_commands (command_id, trip_id) VALUES ($1, $2) ON CONFLICT (command_id) DO NOTHING", commandID, tripID)
	if err != nil {
		return false, fmt.Errorf("claim processed command: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
