package models

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrNoResults is returned when there's no results table for a job.
var ErrNoResults = errors.New("no results found for the job")

// ResultBackend represents a result backend to which results
// from an executed SQL job are written.
type ResultBackend interface {
	NewResultSet(dbName, taskName string, ttl time.Duration) (ResultSet, error)

	// GetRows reads back the results of a job. It returns ErrNoResults if there are none.
	GetRows(ctx context.Context, jobID string, limit, offset int) (*sql.Rows, error)

	// Drop deletes the results of a job and reports whether there were any.
	Drop(jobID string) (bool, error)

	// Cleanup deletes all the results that have expired and returns their number.
	Cleanup(now time.Time) (int, error)
}

// ResultSet represents the set of results from an individual job that's executed.
type ResultSet interface {
	RegisterColTypes([]string, []*sql.ColumnType) error
	IsColTypesRegistered() bool
	WriteCols([]string) error
	WriteRow([]interface{}) error
	Flush() error
	Close() error
}
