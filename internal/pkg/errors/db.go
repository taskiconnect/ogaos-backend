package apperr

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"ogaos-backend/internal/pkg/usererr"
)

// FromDB converts a database error into a user-safe error while keeping the
// original as the internal cause for logs. Constraint-specific wording lives in
// usererr.FromSQLState.
func FromDB(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return usererr.New(usererr.CodeNotFound, err)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return usererr.FromSQLState(pgErr.Code, pgErr.ConstraintName, err)
	}
	return usererr.Classify(err, 500)
}
