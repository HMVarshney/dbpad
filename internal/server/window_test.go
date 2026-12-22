package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWindowTheme(t *testing.T) {
	var received []WindowTheme
	handler := New(Config{SetWindowTheme: func(theme WindowTheme, mode ThemeMode) {
		received = append(received, theme)
		if mode != ThemeModeSystem {
			t.Errorf("mode %q", mode)
		}
	}})
	for body, wantStatus := range map[string]int{
		`{"theme":"light","mode":"system"}`: http.StatusNoContent,
		`{"theme":"pink","mode":"system"}`:  http.StatusBadRequest,
		`{"theme":"light","mode":"pink"}`:   http.StatusBadRequest,
	} {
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
