package main

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
)

const (
	defaultResultRows = 1000
	maxResultRows     = 10000
)

// resultsPage is one page of the results of a job.
type resultsPage struct {
	Columns []string         `json:"columns"`
	Rows    []map[string]any `json:"rows"`
	Limit   int              `json:"limit"`
	Offset  int              `json:"offset"`
	HasMore bool             `json:"has_more"`
}

// handleGetResults returns the results of a job, as pages of JSON or as a CSV file.
func (a *Handlers) handleGetResults(w http.ResponseWriter, r *http.Request) {
	var (
		jobID  = chi.URLParam(r, "jobID")
		q      = r.URL.Query()
		format = q.Get("format")
		isCSV  = format == "csv"
	)
	if format != "" && format != "json" && !isCSV {
		a.sendErrorResponse(w, "`format` should be json or csv", http.StatusBadRequest)
		return
	}

	// A CSV has everything by default.
	limit, max := defaultResultRows, maxResultRows
	if isCSV {
		limit, max = 0, 0
	}
	limit, err := parseCount(q.Get("limit"), limit, max)
	if err != nil {
		a.sendErrorResponse(w, "invalid `limit`: "+err.Error(), http.StatusBadRequest)
		return
	}
	offset, err := parseCount(q.Get("offset"), 0, 0)
	if err != nil {
		a.sendErrorResponse(w, "invalid `offset`: "+err.Error(), http.StatusBadRequest)
		return
	}

	// For JSON, ask for an extra row to know if there's another page.
	n := limit
	if !isCSV {
		n++
	}
	rows, err := a.co.GetResults(r.Context(), jobID, n, offset)
	a.audit(r, "download", err, "job_id", jobID, "format", map[bool]string{true: "csv", false: "json"}[isCSV])
	if err != nil {
		a.log.Error("could not read results", "error", err, "job_id", jobID)
		a.sendErrorResponse(w, "could not read the results: "+errText(err), errStatus(err))
		return
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		a.sendErrorResponse(w, "could not read the results", http.StatusInternalServerError)
		return
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		a.sendErrorResponse(w, "could not read the results", http.StatusInternalServerError)
		return
	}

	if isCSV {
		a.writeCSV(w, jobID, rows, cols, types)
		return
	}

	out := resultsPage{Columns: cols, Rows: []map[string]any{}, Limit: limit, Offset: offset}
	err = eachRow(rows, len(cols), func(vals []any) error {
		if len(out.Rows) == limit {
			out.HasMore = true
			return nil
		}
		row := make(map[string]any, len(cols))
		for i, v := range vals {
			row[cols[i]] = jsonValue(v, types[i].DatabaseTypeName())
		}
		out.Rows = append(out.Rows, row)
		return nil
	})
	if err != nil {
		a.log.Error("could not read results", "error", err, "job_id", jobID)
		a.sendErrorResponse(w, "could not read the results", http.StatusInternalServerError)
		return
	}

	a.sendResponse(w, out)
}

func (a *Handlers) writeCSV(w http.ResponseWriter, jobID string, rows *sql.Rows, cols []string, types []*sql.ColumnType) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.csv"`, jobID))

	c := csv.NewWriter(w)
	err := c.Write(cols)
	if err == nil {
		rec := make([]string, len(cols))
		err = eachRow(rows, len(cols), func(vals []any) error {
			for i, v := range vals {
				rec[i] = textValue(v, types[i].DatabaseTypeName())
			}
			return c.Write(rec)
		})
	}
	c.Flush()
	if err == nil {
		err = c.Error()
	}
	if err != nil {
		// The response has already started. Break the connection, so that
		// an incomplete file isn't mistaken for a complete one.
		a.log.Error("could not send all the results", "error", err, "job_id", jobID)
		panic(http.ErrAbortHandler)
	}
}

// eachRow scans every row and passes its values to fn.
func eachRow(rows *sql.Rows, num int, fn func([]any) error) error {
	var (
		vals = make([]any, num)
		ptrs = make([]any, num)
	)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if err := fn(vals); err != nil {
			return err
		}
	}
	return rows.Err()
}

// textValue formats a value from the results DB as plain text.
func textValue(v any, typ string) string {
	switch t := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(t)
	case time.Time:
		switch typ {
		case "DATE":
			return t.Format("2006-01-02")
		case "TIMESTAMPTZ":
			return t.Format(time.RFC3339Nano)
		}
		return t.Format("2006-01-02 15:04:05.999999")
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// jsonValue formats a value from the results DB for JSON. Decimals are written with
// all their digits, exactly as they are in the database.
func jsonValue(v any, typ string) any {
	switch t := v.(type) {
	case []byte:
		switch typ {
		case "DECIMAL", "NUMERIC", "BIGINT", "DOUBLE":
			// NaN and Infinity are valid in Postgres, but not in JSON.
			if json.Valid(t) {
				return json.RawMessage(t)
			}
		case "JSON", "JSONB":
			return json.RawMessage(t)
		}
		return string(t)
	case time.Time:
		return textValue(t, typ)
	}
	return v
}

// parseCount parses a limit or an offset. A max of 0 means that there's no upper limit.
func parseCount(s string, def, max int) (int, error) {
	if s == "" {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("expected a positive number")
	}
	if max > 0 && (n == 0 || n > max) {
		return 0, fmt.Errorf("expected a number from 1 to %d", max)
	}
	return n, nil
}

// errText returns the error if it's of use to the caller. Anything else
// can have details of the database, and goes only into the server's log.
func errText(err error) string {
	if errStatus(err) == http.StatusInternalServerError {
		return "internal error"
	}
	return err.Error()
}
