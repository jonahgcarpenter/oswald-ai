package database

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
)

type schemaMigration struct {
	From int
	To   int
	SQL  string
}

//go:embed migrations/001_v1_to_v2.sql
var migrationV1ToV2 string

var schemaMigrations = []schemaMigration{
	{From: 1, To: 2, SQL: migrationV1ToV2},
}

// applySchemaMigrations runs the approved ordered migration chain from the
// stored schema version to the target version. The caller owns the transaction
// so any failure rolls back the database unchanged.
func applySchemaMigrations(ctx context.Context, tx *sql.Tx, from, to int) error {
	for version := from; version < to; {
		var next *schemaMigration
		for i := range schemaMigrations {
			if schemaMigrations[i].From == version {
				next = &schemaMigrations[i]
				break
			}
		}
		if next == nil || next.To <= version || next.To > to {
			return ErrIncompatibleSchema
		}
		if _, err := tx.ExecContext(ctx, next.SQL); err != nil {
			return fmt.Errorf("apply profile schema migration %d to %d: %w", next.From, next.To, err)
		}
		version = next.To
	}
	return nil
}
