package core

import (
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/goyesql/v2"
	"github.com/zerodha/dungbeetle/v2/internal/dbpool"
)

// Task represents an SQL query task.
type Task struct {
	Name           string         `json:"name"`
	Queue          string         `json:"queue"`
	Conc           int            `json:"concurrency"`
	Raw            string         `json:"raw,omitempty"`
	Timeout        time.Duration  `json:"-"`
	DBs            dbpool.Pool    `json:"-"`
	ResultBackends ResultBackends `json:"-"`
}

// Tasks maps names to SQL query tasks.
type Tasks map[string]Task

// LoadTasks loads SQL queries from all the .sql files in a given directory.
func (co *Core) LoadTasks(dirs []string) error {
	// Concurrency belongs to a queue. These are the ones set explicitly.
	queueConc := make(map[string]int)
	for _, d := range dirs {
		co.lo.Info("loading SQL queries from directory", "dir", d)
		tasks, err := co.loadTasks(d, queueConc)
		if err != nil {
			return err
		}

		for t, q := range tasks {
			if _, ok := co.tasks[t]; ok {
				return fmt.Errorf("duplicate task %s", t)
			}

			co.tasks[t] = q
		}

		co.lo.Info("loaded tasks (SQL queries)", "count", len(tasks), "dir", d)
	}

	// Setting it on one query of the queue is enough. The rest follow.
	for name, t := range co.tasks {
		if n, ok := queueConc[t.Queue]; ok {
			t.Conc = n
			co.tasks[name] = t
		}
	}

	return nil
}

func (co *Core) loadTasks(dir string, queueConc map[string]int) (Tasks, error) {
	// Discover .sql files.
	files, err := filepath.Glob(path.Join(dir, "*.sql"))
	if err != nil {
		return nil, fmt.Errorf("unable to read SQL directory %s: %v", dir, err)
	}

	if len(files) == 0 {
		return nil, fmt.Errorf("no SQL files found in %s", dir)
	}

	// Parse all discovered SQL files.
	tasks := make(Tasks)
	for _, f := range files {
		q := goyesql.MustParseFile(f)

		for name, s := range q {
			var (
				// A map of DBs are attached to every query. This can be
				// DBs tagged specifically to queries in the SQL file,
				// or will be the map of all avaliable DBs. During execution
				// one of these DBs will be picked randomly.
				srcDBs dbpool.Pool

				srcPool ResultBackends
			)

			// Query already exists.
			if _, ok := tasks[string(name)]; ok {
				return nil, fmt.Errorf("duplicate query %s (%s)", name, f)
			}

			// Are there specific DB's tagged to the query?
			if dbTag, ok := s.Tags["db"]; ok {
				srcDBs, err = co.srcDBs.FilterByTags(strings.Split(dbTag, ","))
				if err != nil {
					return nil, fmt.Errorf("error loading query %s (%s): %v", name, f, err)
				}
			} else {
				// No specific DBs. Attach all.
				srcDBs = co.srcDBs
			}

			// Are there specific result backends tagged to the query?
			if resTags, ok := s.Tags["results"]; ok {
				srcPool, err = filterResultBackends(strings.Split(resTags, ","), co.resultBackends)
				if err != nil {
					return nil, fmt.Errorf("error loading query %s (%s): %v", name, f, err)
				}
			} else {
				// No specific DBs. Attach all.
				srcPool = co.resultBackends
			}

			// Prepare the statement?
			typ := ""
			if _, ok := s.Tags["raw"]; ok {
				typ = "raw"
			} else {
				// Prepare and close statements to validate SQL against each source DB.
				typ = "prepared"
				for _, db := range srcDBs {
					stmt, err := db.Prepare(s.Query)
					if err != nil {
						return nil, fmt.Errorf("error preparing SQL query %s: %v", name, err)
					}
					if err := stmt.Close(); err != nil {
						co.lo.Error("error closing validation statement", "task", name, "error", err)
					}
				}
			}

			// Is there a queue?
			queue := co.opt.DefaultQueue
			if v, ok := s.Tags["queue"]; ok {
				queue = strings.TrimSpace(v)
			}

			conc := co.opt.DefaultGroupConcurrency
			for _, tag := range []string{"conc", "concurrency"} {
				v, ok := s.Tags[tag]
				if !ok {
					continue
				}

				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 {
					return nil, fmt.Errorf("invalid %s '%s' in query %s (%s)", tag, v, name, f)
				}
				if old, ok := queueConc[queue]; ok && old != n {
					return nil, fmt.Errorf("queue %s has two different concurrency values, %d and %d (%s)", queue, old, n, f)
				}
				queueConc[queue] = n
				conc = n
			}

			timeout := co.opt.QueryTimeout
			if v, ok := s.Tags["timeout"]; ok {
				timeout, err = time.ParseDuration(strings.TrimSpace(v))
				if err != nil || timeout < 0 {
					return nil, fmt.Errorf("invalid timeout '%s' in query %s (%s)", v, name, f)
				}
			}

			co.lo.Info("loading task", "task", name, "type", typ, "db", srcDBs.GetNames(), "results", srcPool.GetNames(), "queue", queue)
			tasks[name] = Task{
				Name:           name,
				Queue:          queue,
				Conc:           conc,
				Raw:            s.Query,
				Timeout:        timeout,
				DBs:            srcDBs,
				ResultBackends: srcPool,
			}
		}
	}

	return tasks, nil
}
