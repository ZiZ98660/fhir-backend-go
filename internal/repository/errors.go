package repository

import (
	"errors"
	"fmt"
	"go-fhir-phase1/internal"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func storageError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return internal.ErrNotFound
	}
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) && pgerr.Code == "23505" {
		return fmt.Errorf("%w: resource id already exists", internal.ErrConflict)
	}
	return err
}

func collectData(rows pgx.Rows) ([][]byte, error) {
	defer rows.Close()
	var results [][]byte
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		results = append(results, data)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}
