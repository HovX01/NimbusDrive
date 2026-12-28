package httpserver

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5/middleware"
)

func TestRequestLoggerSkipsOnlyHealthyProbes(t *testing.T) {
	var out bytes.Buffer
	logger := middleware.RequestLogger(requestLogFormatter{&middleware.DefaultLogFormatter{
		Logger: log.New(&out, "", 0), NoColor: true,
	}})
	for _, tc := range []struct {
		method, path string
		status       int
		logged       bool
	}{
		{"GET", "/health", 200, false},
		{"GET", "/health?probe=1", 200, false},
		{"GET", "/health", 503, true},
		{"POST", "/health", 405, true},
		{"GET", "/health/details", 200, true},
	} {
		out.Reset()
		rec := httptest.NewRecorder()
		logger(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
		})).ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status || (out.Len() > 0) != tc.logged {
			t.Errorf("%s %s: status %d, log %q", tc.method, tc.path, rec.Code, out.String())
		}
	}
}
