package core

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/kalbhor/tasqueue/v2"
	"github.com/vmihailenco/msgpack"
	"github.com/zerodha/dungbeetle/v2/models"
)

var (
	// ErrJobExists is returned when a job with the same ID is waiting or running.
	ErrJobExists = errors.New("a job with this ID is already waiting or running")

	// ErrUnknownTask is returned when there's no such task.
	ErrUnknownTask = errors.New("unrecognized task")

	// ErrJobNotFound is returned when there's no such job.
	ErrJobNotFound = errors.New("job not found")
)

const (
	// Prefix that tasqueue uses for storing the state of a job.
	jobMsgPrefix = "job:msg:"

	// Prefix of the flags left for canceled jobs. A slash isn't allowed
	// in job IDs, so it can't clash with one.
	cancelPrefix = "cancel/"

	cancelPollInterval = time.Second
	callbackAttempts   = 3
)

var callbackClient = &http.Client{Timeout: 10 * time.Second}

// isActive tells if a job is waiting, running, or about to be retried.
func isActive(status string) bool {
	return status == tasqueue.StatusStarted || status == tasqueue.StatusProcessing || status == tasqueue.StatusRetrying
}

// cancelKey identifies one particular run of a job. Job IDs can be reused, so canceling
// by the job ID alone could stop a later job that has the same ID.
func cancelKey(m taskMeta, jobID string) string {
	if m.RunID != "" {
		return m.RunID
	}
	return jobID
}

// runKey returns the cancelKey of a queued job message.
func runKey(msg tasqueue.JobMessage) string {
	var m taskMeta
	if msg.Job != nil {
		// On an error, RunID stays empty and the job ID is used.
		_ = msgpack.Unmarshal(msg.Job.Payload, &m)
	}
	return cancelKey(m, msg.ID)
}

func (co *Core) isCanceled(key string) bool {
	b, err := co.opt.Results.Get(context.Background(), cancelPrefix+key)
	return err == nil && len(b) > 0
}

// watchCancel stops a running job if it's canceled through any instance.
func (co *Core) watchCancel(ctx context.Context, cancel context.CancelFunc, key string) {
	t := time.NewTicker(cancelPollInterval)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if co.isCanceled(key) {
				cancel()
				return
			}
		}
	}
}

// ctxError explains why a job's context ended. It returns nil if it hasn't.
func ctxError(ctx context.Context, t Task) error {
	switch {
	case ctx.Err() == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("the query took longer than the time limit of %s", t.Timeout)
	}
	return errJobCanceled
}

// GetResults returns the rows in the results of a job.
func (co *Core) GetResults(ctx context.Context, jobID string, limit, offset int) (*sql.Rows, error) {
	if !reJobID.MatchString(jobID) {
		return nil, models.ErrNoResults
	}

	for _, b := range co.resultBackends {
		rows, err := b.GetRows(ctx, jobID, limit, offset)
		if errors.Is(err, models.ErrNoResults) {
			continue
		}
		return rows, err
	}

	return nil, models.ErrNoResults
}

// dropResults deletes the results of a job from wherever they are.
func (co *Core) dropResults(jobID string) (bool, error) {
	found := false
	for name, b := range co.resultBackends {
		ok, err := b.Drop(jobID)
		if err != nil {
			return found, fmt.Errorf("error deleting results from %s: %w", name, err)
		}
		found = found || ok
	}
	return found, nil
}

// runCleanup periodically deletes the results tables that have expired.
func (co *Core) runCleanup(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()

	for {
		for name, b := range co.resultBackends {
			n, err := b.Cleanup(time.Now())
			if err != nil {
				co.lo.Error("error deleting expired results", "results", name, "error", err)
			}
			if n > 0 {
				co.lo.Info("deleted expired results", "results", name, "tables", n)
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// callback is the body of the request sent when a job finishes.
type callback struct {
	JobID string `json:"job_id"`
	Task  string `json:"task"`
	State string `json:"state"`
	Count int    `json:"count"`
	Error string `json:"error"`
}

// notify sends the outcome of a job to the callback URL, if there is one.
func (co *Core) notify(jobID, task, state string, jobErr error) {
	if co.opt.CallbackURL == "" {
		return
	}

	c := callback{JobID: jobID, Task: task, State: state}
	if jobErr != nil {
		c.Error = jobErr.Error()
	} else if b, err := co.opt.Results.Get(context.Background(), jobID); err == nil {
		c.Count, _ = strconv.Atoi(string(b))
	}

	go func() {
		b, err := json.Marshal(c)
		if err != nil {
			co.lo.Error("error preparing callback", "job_id", jobID, "error", err)
			return
		}

		for i := 1; i <= callbackAttempts; i++ {
			if err = co.sendCallback(b); err == nil {
				return
			}
			if i < callbackAttempts {
				time.Sleep(time.Duration(i) * 2 * time.Second)
			}
		}
		co.lo.Error("callback failed", "job_id", jobID, "error", err)
	}()
}

func (co *Core) sendCallback(body []byte) error {
	req, err := http.NewRequest(http.MethodPost, co.opt.CallbackURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	// Lets the receiver verify that the request came from here.
	if co.opt.CallbackSecret != "" {
		h := hmac.New(sha256.New, []byte(co.opt.CallbackSecret))
		h.Write(body)
		req.Header.Set("X-DungBeetle-Signature", "sha256="+hex.EncodeToString(h.Sum(nil)))
	}

	resp, err := callbackClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("callback returned %s", resp.Status)
	}
	return nil
}
