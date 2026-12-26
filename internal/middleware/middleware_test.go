package middleware

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMaxBodySize(t *testing.T) {
	const limit = 5

	tests := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "пустое тело", body: ""},
		{name: "меньше лимита", body: "abc"},
		{name: "ровно лимит", body: "abcde"},
		{name: "на байт больше лимита", body: "abcdef", wantErr: true},
		{name: "намного больше лимита", body: strings.Repeat("x", 10_000), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				called  bool
				read    []byte
				readErr error
			)
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				read, readErr = io.ReadAll(r.Body)
			})

			req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(tt.body))
			MaxBodySize(limit)(next).ServeHTTP(httptest.NewRecorder(), req)

			if !called {
				t.Fatal("next handler was not called")
			}

			var maxErr *http.MaxBytesError
			if got := errors.As(readErr, &maxErr); got != tt.wantErr {
				t.Fatalf("got MaxBytesError = %v, want %v (err: %v)", got, tt.wantErr, readErr)
			}
			if tt.wantErr {
				if maxErr.Limit != limit {
					t.Errorf("MaxBytesError.Limit = %d, want %d", maxErr.Limit, limit)
				}
				return
			}
			if readErr != nil {
				t.Fatalf("unexpected read error: %v", readErr)
			}
			if string(read) != tt.body {
				t.Errorf("body = %q, want %q", read, tt.body)
			}
		})
	}
}
