package http

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/logdyhq/logdy-core/models"
)

func decodeInitMessage(t *testing.T, body []byte) models.InitMessage {
	t.Helper()

	var init models.InitMessage
	if err := json.Unmarshal(body, &init); err != nil {
		t.Fatalf("response is not a valid init message: %v (%s)", err, body)
	}

	return init
}

func TestStatusExposesUiTitle(t *testing.T) {
	cfg := &Config{
		UiTitle:        "payments-api logs",
		HttpPathPrefix: "/",
	}

	req := httptest.NewRequest("GET", "/api/status", nil)
	w := httptest.NewRecorder()
	handleStatus(cfg, newReadApiFixture(t, 10, 0).clients)(w, req)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	init := decodeInitMessage(t, w.Body.Bytes())
	if init.UiTitle != "payments-api logs" {
		t.Fatalf("expected the configured title, got %q", init.UiTitle)
	}
}

func TestStatusWithoutUiTitle(t *testing.T) {
	cfg := &Config{HttpPathPrefix: "/"}
	cfg.UiTitle = ""

	req := httptest.NewRequest("GET", "/api/status", nil)
	w := httptest.NewRecorder()
	handleStatus(cfg, newReadApiFixture(t, 10, 0).clients)(w, req)

	init := decodeInitMessage(t, w.Body.Bytes())
	if init.UiTitle != "" {
		t.Fatalf("expected an empty title, got %q", init.UiTitle)
	}
}

func TestStatusReportsAuthAndPrefix(t *testing.T) {
	cfg := &Config{UiPass: "secret", HttpPathPrefix: "/logdy/"}

	req := httptest.NewRequest("GET", "/logdy/api/status", nil)
	w := httptest.NewRecorder()
	handleStatus(cfg, newReadApiFixture(t, 10, 0).clients)(w, req)

	init := decodeInitMessage(t, w.Body.Bytes())
	if !init.AuthRequired {
		t.Fatal("expected authRequired to be true when a password is configured")
	}
	if init.ApiPrefix != "/logdy/" {
		t.Fatalf("expected the api prefix to be reported, got %q", init.ApiPrefix)
	}
}
