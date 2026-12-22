package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWindowTheme(t *testing.T) {
	var received []WindowTheme
	handler := New(Config{SetWindowTheme: func(theme WindowTheme) { received = append(received, theme) }})
	for body, wantStatus := range map[string]int{`{"theme":"light"}`: http.StatusNoContent, `{"theme":"pink"}`: http.StatusBadRequest} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/window/theme", strings.NewReader(body)))
		if recorder.Code != wantStatus {
			t.Errorf("%s: got %d, want %d", body, recorder.Code, wantStatus)
		}
	}
	if len(received) != 1 || received[0] != WindowThemeLight {
		t.Errorf("window received %v", received)
	}
}
