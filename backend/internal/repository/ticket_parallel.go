package repository

import (
	"context"
	"database/sql"

	"golang.org/x/sync/errgroup"
)

func canParallelizeTicketSQLDB(db *sql.DB) bool {
	return isPostgresDriver(db)
}

// runTicketTasks runs read-only tasks sequentially for non-Postgres drivers
// (sqlmock, sqlite-style test doubles) and concurrently on PostgreSQL.
func runTicketTasks(ctx context.Context, parallel bool, fns ...func(context.Context) error) error {
	if !parallel || len(fns) <= 1 {
		for _, fn := range fns {
			if fn == nil {
				continue
			}
			if err := fn(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	g, gCtx := errgroup.WithContext(ctx)
	for _, fn := range fns {
		if fn == nil {
			continue
		}
		task := fn
		g.Go(func() error {
			return task(gCtx)
		})
	}
	return g.Wait()
}
