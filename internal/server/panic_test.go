package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPanicInAHandlerIsAServerError(t *testing.T) {
	handler := (&server{}).guard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/history", nil))
	if recorder.Code != http.StatusInternalServerError || !strings.Contains(recorder.Body.String(), "boom") {
		t.Fatalf("got %d %s", recorder.Code, recorder.Body.String())
	}
}
