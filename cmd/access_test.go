package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLoadAPIKeys(t *testing.T) {
	if _, err := loadAPIKeys(map[string]string{"a": "short"}); err == nil {
		t.Error("accepted a short key")
	}
	if _, err := loadAPIKeys(map[string]string{"a": "0123456789abcdef", "b": "0123456789abcdef"}); err == nil {
		t.Error("accepted the same key twice")
	}
}

func TestAuthenticate(t *testing.T) {
	a := &Handlers{apiKeys: map[string]string{"0123456789abcdef": "bva"}}
	h := a.authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" && r.Context().Value(callerKey) != "bva" {
			t.Error("the caller's name is missing")
		}
	}))

	for _, c := range []struct {
		path, header, value string
		want                int
	}{
		{"/tasks", "Authorization", "Bearer 0123456789abcdef", 200},
		{"/tasks", "X-API-Key", "0123456789abcdef", 200},
		{"/tasks", "Authorization", "Bearer 0123456789abcdeX", 401},
		{"/tasks", "Authorization", "0123456789abcdef", 401},
		{"/tasks", "Other", "", 401},
		{"/health", "Other", "", 200},
	} {
		r := httptest.NewRequest("GET", c.path, nil)
		r.Header.Set(c.header, c.value)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s with %s=%q: got %d, want %d", c.path, c.header, c.value, w.Code, c.want)
		}
	}
}

func TestRedactHeaders(t *testing.T) {
	h := http.Header{"Authorization": {"Bearer secret"}, "Accept": {"*/*"}}
	out := redactHeaders(h)
	if out.Get("Authorization") != "[hidden]" || out.Get("Accept") != "*/*" || h.Get("Authorization") != "Bearer secret" {
		t.Errorf("unexpected headers: %v, %v", out, h)
	}
}
