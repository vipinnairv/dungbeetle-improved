package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
)

type ctxKey string

const callerKey ctxKey = "caller"

// Shorter keys are too easy to guess.
const minKeyLen = 16

// loadAPIKeys takes the configured name = "key" pairs and maps the keys to the names.
func loadAPIKeys(conf map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(conf))
	for name, key := range conf {
		if len(key) < minKeyLen {
			return nil, fmt.Errorf("the key of '%s' should have at least %d characters", name, minKeyLen)
		}
		if other, ok := out[key]; ok {
			return nil, fmt.Errorf("'%s' and '%s' have the same key", name, other)
		}
		out[key] = name
	}
	return out, nil
}

// findCaller returns the name of the app an API key belongs to.
func (a *Handlers) findCaller(key string) (string, bool) {
	var (
		got   = sha256.Sum256([]byte(key))
		name  string
		found bool
	)
	// Go through all of them so that the time taken doesn't reveal anything.
	for k, n := range a.apiKeys {
		want := sha256.Sum256([]byte(k))
		if subtle.ConstantTimeCompare(got[:], want[:]) == 1 {
			name, found = n, true
		}
	}
	return name, found
}

// authenticate lets only requests with a valid API key through.
// /health is open, so that monitoring tools don't need a key.
func (a *Handlers) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}

		key := r.Header.Get("X-API-Key")
		if t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			key = t
		}

		name, ok := a.findCaller(key)
		if !ok {
			a.audit(r, "login", errors.New("invalid API key"), "path", r.URL.Path)
			a.sendErrorResponse(w, "missing or invalid API key", http.StatusUnauthorized)
			return
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey, name)))
	})
}

// redactHeaders hides the credentials in headers that go into the debug log.
func redactHeaders(h http.Header) http.Header {
	h = h.Clone()
	for _, k := range []string{"Authorization", "X-Api-Key", "Cookie"} {
		if h.Get(k) != "" {
			h.Set(k, "[hidden]")
		}
	}
	return h
}

// newAuditLog opens the audit file, which has one JSON object on every line.
func newAuditLog(path string) (*slog.Logger, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}

	return slog.New(slog.NewJSONHandler(f, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, at slog.Attr) slog.Attr {
			switch at.Key {
			case slog.LevelKey:
				return slog.Attr{}
			case slog.MessageKey:
				at.Key = "action"
			}
			return at
		},
	})), nil
}

// audit records an action. `app` is the owner of the API key. `user` is what the app
// says in the X-Requested-By header, so it's only as reliable as the app.
func (a *Handlers) audit(r *http.Request, action string, err error, attrs ...any) {
	if a.auditLog == nil {
		return
	}

	app, _ := r.Context().Value(callerKey).(string)
	attrs = append([]any{"app", app, "user", r.Header.Get("X-Requested-By"), "remote", r.RemoteAddr}, attrs...)
	attrs = append(attrs, "ok", err == nil)
	if err != nil {
		attrs = append(attrs, "error", err.Error())
	}
	a.auditLog.Info(action, attrs...)
}
