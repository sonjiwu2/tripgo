package trip

import (
	"context"
	"fmt"

	"github.com/sonjiwu2/tripgo/internal/infra/postgres/transaction"
)

func (r *Repo) RememberCommand(ctx context.Context, commandID, tripID string) (bool, error) {
	tx, ok := transaction.Current(ctx)
	if !ok {
		return false, fmt.Errorf("запись команды требует транзакции")
	}

	ctx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()

	tag, err := tx.Exec(ctx, `
  INSERT INTO processed_commands (command_id, trip_id)
  VALUES ($1, $2)
  ON CONFLICT (command_id) DO NOTHING`, commandID, tripID)
	if err != nil {
		return false, fmt.Errorf("не удалось записать идентификатор команды: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
