// Package sqldb is a general SQL DB backend implementation that takes an stdlib
// sql.DB connection and creates tables and writes results to it.
// It has explicit support for MySQL and PostGres for handling differences in
// SQL dialects, but should ideally work with any standard SQL backend.
package sqldb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
	"github.com/zerodha/dungbeetle/v2/models"
)

const (
	dbTypePostgres = "postgres"
	dbTypeMysql    = "mysql"

	// registryTable keeps one row per results table, so that DungBeetle knows
	// which tables it created and when they expire. Cleanup and purge only ever
	// touch tables that are listed here.
	registryTable = "dungbeetle_results"

	// Limits for one multi-row INSERT on MySQL.
	maxBatchRows   = 500
	maxBatchParams = 65535
	maxBatchBytes  = 1 << 20

	// Life of a half written MySQL table left behind by a crash.
	stagingTTL = 24 * time.Hour
)

// Opt represents SQL DB backend's options.
type Opt struct {
	DBType         string
	ResultsTable   string
	UnloggedTables bool
}

// SqlDB represents the SqlDB backend.
type SqlDB struct {
	db     *sql.DB
	opt    Opt
	logger *slog.Logger
}

// SQLDBResultSet represents a writer that saves results to a sqlDB backend.
// Rows are first written to a staging table, which replaces the final results
// table only in Flush(). A job that fails midway doesn't leave a partial table,
// and results from an earlier run with the same job ID stay readable till then.
type SQLDBResultSet struct {
	jobID    string
	taskName string
	tbl      string
	staging  string
	ttl      time.Duration

	cols     []string
	schema   *insertSchema
	tx       *sql.Tx
	stmt     *sql.Stmt
	args     []any
	argBytes int
	flushed  bool

	backend *SqlDB
}

// insertSchema contains the generated SQL for creating tables
// and inserting rows.
type insertSchema struct {
	dropTable   string
	createTable string
	insertRow   string
}

// NewSQLBackend returns a new sqlDB result backend instance.
func NewSQLBackend(db *sql.DB, opt Opt, lo *slog.Logger) (*SqlDB, error) {
	if opt.ResultsTable == "" {
		opt.ResultsTable = "results_%s"
	}

	return &SqlDB{db: db, opt: opt, logger: lo}, nil
}

// Init creates the table that keeps track of results tables.
func (s *SqlDB) Init() error {
	q := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		table_name VARCHAR(191) NOT NULL PRIMARY KEY,
		task_name TEXT NOT NULL,
		created_at BIGINT NOT NULL,
		expires_at BIGINT NOT NULL)`, s.quoteIdentifier(registryTable))

	// Two instances starting together can race on Postgres even with
	// IF NOT EXISTS, so try once more before giving up.
	_, err := s.db.Exec(q)
	if err != nil {
		_, err = s.db.Exec(q)
	}
	return err
}

// tableName returns the name of the results table of a job.
func (s *SqlDB) tableName(jobID string) string {
	return fmt.Sprintf(s.opt.ResultsTable, jobID)
}

// NewResultSet returns a new instance of an sqlDB result writer.
// A new instance should be acquired for every individual job result
// to be written to the backend and then thrown away.
func (s *SqlDB) NewResultSet(jobID, taskName string, ttl time.Duration) (models.ResultSet, error) {
	tbl := s.tableName(jobID)

	// PostgreSQL truncates long names, which can result in ID collisions.
	if s.opt.DBType == dbTypePostgres && len(tbl) > 63 {
		return nil, errors.New("results table name exceeds 63 bytes")
	}

	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}

	return &SQLDBResultSet{
		jobID:    jobID,
		taskName: taskName,
		backend:  s,
		tbl:      tbl,
		staging:  "dungbeetle_tmp_" + hex.EncodeToString(b),
		ttl:      ttl,
	}, nil
}

// RegisterColTypes takes the column types of the result set and generates the
// schema of the results table from them. It's done for every run, so that a
// change in the source table is picked up without restarting the server.
func (w *SQLDBResultSet) RegisterColTypes(cols []string, colTypes []*sql.ColumnType) error {
	if w.IsColTypesRegistered() {
		return errors.New("column types are already registered")
	}

	schema := w.backend.createTableSchema(cols, colTypes)
	w.schema = &schema
	w.cols = append([]string(nil), cols...)

	return nil
}

// IsColTypesRegistered checks whether the column types are registered for this result set.
func (w *SQLDBResultSet) IsColTypesRegistered() bool {
	return w.schema != nil
}

// WriteCols creates the staging table and prepares it for receiving rows.
// This should only be called once on a ResultWriter instance.
func (w *SQLDBResultSet) WriteCols(cols []string) error {
	if w.tx != nil {
		return fmt.Errorf("columns for '%s' are already written", w.taskName)
	}
	if w.schema == nil {
		return fmt.Errorf("column types for '%s' have not been registered", w.taskName)
	}

	var (
		s      = w.backend
		create = strings.Replace(w.schema.createTable, "%s", s.quoteIdentifier(w.staging), 1)
	)

	// MySQL commits on every CREATE / DROP, so the table can't be a part of the
	// transaction. Record it first so that cleanup finds it even after a crash.
	if s.opt.DBType != dbTypePostgres {
		if err := s.register(s.db, w.staging, w.taskName, stagingTTL); err != nil {
			return err
		}
		if _, err := s.db.Exec(create); err != nil {
			return err
		}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	w.tx = tx

	if s.opt.DBType != dbTypePostgres {
		return nil
	}

	if _, err := tx.Exec(create); err != nil {
		return err
	}
	w.stmt, err = tx.Prepare(pq.CopyIn(w.staging, w.cols...))

	return err
}

// WriteRow writes an individual row from a result set to the backend.
// Postgres rows are streamed with COPY and MySQL rows are sent in batches.
func (w *SQLDBResultSet) WriteRow(row []interface{}) error {
	if w.tx == nil {
		return fmt.Errorf("columns for '%s' have not been written", w.taskName)
	}

	vals := make([]any, len(row))
	for i, v := range row {
		vals[i] = normalize(v)
	}

	if w.backend.opt.DBType == dbTypePostgres {
		_, err := w.stmt.Exec(vals...)
		return err
	}

	for _, v := range vals {
		if s, ok := v.(string); ok {
			w.argBytes += len(s)
		}
	}
	w.args = append(w.args, vals...)

	if len(w.args) >= w.batchRows()*len(w.cols) || w.argBytes >= maxBatchBytes {
		return w.writeBatch()
	}
	return nil
}

// batchRows returns the number of rows that go into one full MySQL batch.
func (w *SQLDBResultSet) batchRows() int {
	return max(1, min(maxBatchRows, maxBatchParams/max(1, len(w.cols))))
}

// writeBatch sends the buffered rows to MySQL in a single INSERT.
func (w *SQLDBResultSet) writeBatch() error {
	if len(w.args) == 0 {
		return nil
	}

	var (
		n   = len(w.args) / len(w.cols)
		ins = strings.Replace(w.schema.insertRow, "%s", w.backend.quoteIdentifier(w.staging), 1)
		err error
	)
	if n > 1 {
		group := ",(" + strings.TrimSuffix(strings.Repeat("?,", len(w.cols)), ",") + ")"
		ins += strings.Repeat(group, n-1)
	}

	// Most batches are of the same size, so their statement is prepared once.
	if n == w.batchRows() {
		if w.stmt == nil {
			if w.stmt, err = w.tx.Prepare(ins); err != nil {
				return err
			}
		}
		_, err = w.stmt.Exec(w.args...)
	} else {
		_, err = w.tx.Exec(ins, w.args...)
	}

	w.args, w.argBytes = w.args[:0], 0
	return err
}

// Flush writes everything that's pending and puts the finished table in place.
func (w *SQLDBResultSet) Flush() error {
	if w.tx == nil {
		return errors.New("nothing to flush")
	}

	var (
		s    = w.backend
		drop = strings.Replace(w.schema.dropTable, "%s", s.quoteIdentifier(w.tbl), 1)
		ren  = fmt.Sprintf("ALTER TABLE %s RENAME TO %s", s.quoteIdentifier(w.staging), s.quoteIdentifier(w.tbl))
	)

	if s.opt.DBType == dbTypePostgres {
		// An Exec() without arguments ends the COPY.
		if _, err := w.stmt.Exec(); err != nil {
			return err
		}
		if err := w.stmt.Close(); err != nil {
			return err
		}
		for _, q := range []string{drop, ren} {
			if _, err := w.tx.Exec(q); err != nil {
				return err
			}
		}
		if err := s.register(w.tx, w.tbl, w.taskName, w.ttl); err != nil {
			return err
		}
		if err := w.tx.Commit(); err != nil {
			return err
		}
		w.flushed = true
		return nil
	}

	if err := w.writeBatch(); err != nil {
		return err
	}
	if err := w.tx.Commit(); err != nil {
		return err
	}
	for _, q := range []string{drop, ren} {
		if _, err := s.db.Exec(q); err != nil {
			return err
		}
	}
	w.flushed = true
	if err := s.register(s.db, w.tbl, w.taskName, w.ttl); err != nil {
		return err
	}
	return s.unregister(w.staging)
}

// Close releases the connection. If the results weren't flushed,
// everything that was written is discarded.
func (w *SQLDBResultSet) Close() error {
	if w.flushed || w.tx == nil && w.backend.opt.DBType == dbTypePostgres {
		return nil
	}

	var err error
	if w.tx != nil {
		if err = w.tx.Rollback(); errors.Is(err, sql.ErrTxDone) {
			err = nil
		}
	}

	if w.backend.opt.DBType != dbTypePostgres && w.schema != nil {
		if _, dErr := w.backend.db.Exec("DROP TABLE IF EXISTS " + w.backend.quoteIdentifier(w.staging)); dErr != nil {
			return dErr
		}
		return errors.Join(err, w.backend.unregister(w.staging))
	}

	return err
}

// execer is satisfied by both *sql.DB and *sql.Tx.
type execer interface {
	Exec(string, ...any) (sql.Result, error)
}

// register records a table and its expiry. A ttl of 0 means that it never expires.
func (s *SqlDB) register(e execer, tbl, taskName string, ttl time.Duration) error {
	var (
		now = time.Now()
		exp int64
	)
	if ttl > 0 {
		exp = now.Add(ttl).Unix()
	}

	q := "INSERT INTO `" + registryTable + "` (table_name, task_name, created_at, expires_at) VALUES (?, ?, ?, ?) " +
		"ON DUPLICATE KEY UPDATE task_name = VALUES(task_name), created_at = VALUES(created_at), expires_at = VALUES(expires_at)"
	if s.opt.DBType == dbTypePostgres {
		q = `INSERT INTO "` + registryTable + `" (table_name, task_name, created_at, expires_at) VALUES ($1, $2, $3, $4) ` +
			`ON CONFLICT (table_name) DO UPDATE SET task_name = EXCLUDED.task_name, created_at = EXCLUDED.created_at, expires_at = EXCLUDED.expires_at`
	}
	_, err := e.Exec(q, tbl, taskName, now.Unix(), exp)

	return err
}

func (s *SqlDB) unregister(tbl string) error {
	_, err := s.db.Exec("DELETE FROM "+s.quoteIdentifier(registryTable)+" WHERE table_name = "+s.placeholder(1), tbl)
	return err
}

// Drop deletes the results table of a job, if there is one.
func (s *SqlDB) Drop(jobID string) (bool, error) {
	return s.drop(s.tableName(jobID), 0)
}

// drop removes a registered table. If expiredBy is set, the table is dropped only
// if it had expired by then. The check and the removal happen in one statement, so
// that a table that was just rewritten by a new job isn't dropped.
func (s *SqlDB) drop(tbl string, expiredBy int64) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	q := "DELETE FROM " + s.quoteIdentifier(registryTable) + " WHERE table_name = " + s.placeholder(1)
	args := []any{tbl}
	if expiredBy > 0 {
		q += " AND expires_at > 0 AND expires_at <= " + s.placeholder(2)
		args = append(args, expiredBy)
	}

	res, err := tx.Exec(q, args...)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.Exec("DROP TABLE IF EXISTS " + s.quoteIdentifier(tbl)); err != nil {
		return false, err
	}

	return true, tx.Commit()
}

// Cleanup drops all the results tables that have expired and returns their number.
func (s *SqlDB) Cleanup(now time.Time) (int, error) {
	rows, err := s.db.Query("SELECT table_name FROM "+s.quoteIdentifier(registryTable)+
		" WHERE expires_at > 0 AND expires_at <= "+s.placeholder(1), now.Unix())
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var tbls []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return 0, err
		}
		tbls = append(tbls, t)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()

	num := 0
	for _, t := range tbls {
		ok, err := s.drop(t, now.Unix())
		if err != nil {
			return num, fmt.Errorf("error dropping %s: %w", t, err)
		}
		if ok {
			num++
		}
	}

	return num, nil
}

// GetRows returns the rows in the results table of a job, in the order in which they
// were written. If there are no results, it returns models.ErrNoResults.
// A limit of 0 returns everything.
func (s *SqlDB) GetRows(ctx context.Context, jobID string, limit, offset int) (*sql.Rows, error) {
	var (
		tbl = s.tableName(jobID)
		n   int
	)
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+s.quoteIdentifier(registryTable)+
		" WHERE table_name = "+s.placeholder(1), tbl).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, models.ErrNoResults
	}

	q := "SELECT * FROM " + s.quoteIdentifier(tbl)
	if s.opt.DBType == dbTypePostgres {
		// The physical position of a row. Results tables are never updated,
		// so this is the order in which rows were written.
		q += " ORDER BY ctid"
	}
	if limit <= 0 && offset > 0 {
		limit = math.MaxInt64
	}
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d OFFSET %d", limit, max(0, offset))
	}

	return s.db.QueryContext(ctx, q)
}

// normalize converts values that the drivers read as raw bytes, or that
// can't be passed on as they are, into something every results DB accepts.
func normalize(v any) any {
	switch t := v.(type) {
	case []byte:
		return string(t)
	case uint64:
		return strconv.FormatUint(t, 10)
	case float32:
		return strconv.FormatFloat(float64(t), 'g', -1, 32)
	}
	return v
}

// colType maps a column type in the source DB to a type in the results DB.
func (s *SqlDB) colType(c *sql.ColumnType) string {
	var (
		typ   = c.DatabaseTypeName()
		mysql = s.opt.DBType == dbTypeMysql
	)

	switch typ {
	case "INT2", "INT4", "INT8", "TINYINT", "SMALLINT", "INT", "MEDIUMINT", "BIGINT",
		"UNSIGNED TINYINT", "UNSIGNED SMALLINT", "UNSIGNED MEDIUMINT", "UNSIGNED INT":
		return "BIGINT"
	case "UNSIGNED BIGINT":
		// Doesn't fit in a signed BIGINT.
		return "DECIMAL(20,0)"
	case "FLOAT4", "FLOAT8", "FLOAT", "DOUBLE":
		// A plain DECIMAL is DECIMAL(10,0) on MySQL, which rounds off the fraction.
		if mysql {
			return "DOUBLE"
		}
		return "DECIMAL"
	case "DECIMAL", "NUMERIC":
		if mysql {
			// Preserve valid source precision and scale.
			if prec, scale, ok := c.DecimalSize(); ok && prec >= 1 && prec <= 65 && scale >= 0 && scale <= 30 && scale <= prec {
				return fmt.Sprintf("DECIMAL(%d,%d)", prec, scale)
			}
			// The source has no fixed scale, for instance NUMERIC or SUM() on Postgres.
			return "DECIMAL(38,9)"
		}
		return "DECIMAL"
	case "TIMESTAMP", "DATETIME":
		return "TIMESTAMP"
	case "TIMESTAMPTZ":
		if mysql {
			return "TIMESTAMP"
		}
		return "TIMESTAMPTZ"
	case "DATE":
		return "DATE"
	case "BOOL", "BOOLEAN":
		return "BOOLEAN"
	case "JSON", "JSONB":
		if mysql {
			return "JSON"
		}
		return "JSONB"
	case "_INT4", "_INT8", "_TEXT":
		if s.opt.DBType == dbTypePostgres {
			return typ
		}
	}

	// This includes VARCHAR as drivers don't always report its length.
	return "TEXT"
}

// createTableSchema takes an SQL query results, gets its column names and types,
// and generates a sqlDB CREATE TABLE() schema for the results.
func (s *SqlDB) createTableSchema(cols []string, colTypes []*sql.ColumnType) insertSchema {
	var (
		names    = make([]string, len(cols))
		vals     = make([]string, len(cols))
		fields   = make([]string, len(cols))
		unlogged string
	)

	for i := range cols {
		names[i] = s.quoteIdentifier(cols[i])
		vals[i] = s.placeholder(i + 1)

		typ := s.colType(colTypes[i])
		if nullable, ok := colTypes[i].Nullable(); ok && !nullable {
			typ += " NOT NULL"
		}
		fields[i] = names[i] + " " + typ
	}

	// If the DB is Postgres, optionally create an "unlogged" table that disables
	// WAL, improving performance of throw-away cache tables.
	// https://www.postgresql.org/docs/current/sql-createtable.html
	if s.opt.DBType == dbTypePostgres && s.opt.UnloggedTables {
		unlogged = "UNLOGGED"
	}

	return insertSchema{
		dropTable:   "DROP TABLE IF EXISTS %s",
		createTable: fmt.Sprintf("CREATE %s TABLE %%s (%s)", unlogged, strings.Join(fields, ",")),
		insertRow:   fmt.Sprintf("INSERT INTO %%s (%s) VALUES (%s)", strings.Join(names, ","), strings.Join(vals, ",")),
	}
}

// placeholder returns the nth value placeholder (starting at 1) for the database type.
func (s *SqlDB) placeholder(n int) string {
	if s.opt.DBType == dbTypePostgres {
		return fmt.Sprintf("$%d", n)
	}
	return "?"
}

// quoteIdentifier quotes an identifier (table or column name) based on the database type
func (s *SqlDB) quoteIdentifier(name string) string {
	if s.opt.DBType == dbTypePostgres {
		return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	}

	// MySQL uses backticks
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}
