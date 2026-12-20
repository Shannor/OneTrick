package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	clog "github.com/Shannor/canonical-logger"
	"github.com/gin-gonic/gin"
)

func TestGCPHandler(t *testing.T) {
	var buf bytes.Buffer
	handler := NewGCPHandlerWithWriter(&buf, slog.LevelDebug)
	ctx := clog.NewContextWithLogger(t.Context(), slog.New(handler))

	_ = clog.Run(ctx, "session-warning-test", func(ctx context.Context) error {
		clog.WithWarning(ctx, "sessionMetadataUnavailable", nil)
		clog.Group(ctx, "request").Fields(clog.Fields{
			"sessionId": "test-session-123",
			"userId":    "user-456",
		}).Warning("sessionSummaryUnavailable", clog.Fields{"err": "summary missing"}).
			Warning("sessionRankUnavailable", nil)
		return nil
	})

	var event struct {
		Time, Severity, Message string
		Labels                  map[string]string `json:"logging.googleapis.com/labels"`
		Warnings                []struct{ Code string }
		Request                 struct {
			SessionID, UserID string
			Warnings          []struct{ Code, Err string }
		}
	}
	if err := json.Unmarshal(buf.Bytes(), &event); err != nil {
		t.Fatalf("failed to decode the canonical event: %v", err)
	}
	if event.Time == "" || event.Severity != "WARNING" || event.Message != "session-warning-test-success" {
		t.Errorf("unexpected event metadata: %+v", event)
	}
	if event.Request.SessionID != "test-session-123" || event.Request.UserID != "user-456" {
		t.Errorf("unexpected request fields: %+v", event.Request)
	}
	if got := event.Warnings; len(got) != 1 || got[0].Code != "sessionMetadataUnavailable" {
		t.Errorf("unexpected event warnings: %+v", got)
	}
	if got := event.Request.Warnings; len(got) != 2 || got[0].Code != "sessionSummaryUnavailable" ||
		got[0].Err != "summary missing" || got[1].Code != "sessionRankUnavailable" {
		t.Errorf("unexpected request warnings: %+v", got)
	}
	if event.Labels["logger"] != "onetrick-service" {
		t.Errorf("unexpected Cloud Logging labels: %+v", event.Labels)
	}
}

func TestSlogRecovery(t *testing.T) {
	var buf bytes.Buffer
	handler := NewGCPHandlerWithWriter(&buf, slog.LevelInfo)
	slog.SetDefault(slog.New(handler))

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(CanonicalLogger())
	r.Use(SlogRecovery())

	r.GET("/panic", func(c *gin.Context) {
		panic("test panic message")
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/panic", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("Expected status code 500, got %d", w.Code)
	}

	var parsed map[string]any
	err := json.Unmarshal(buf.Bytes(), &parsed)
	if err != nil {
		t.Fatalf("Failed to unmarshal log output: %v, raw: %s", err, buf.String())
	}

	if parsed["severity"] != "ERROR" {
		t.Errorf("Expected severity 'ERROR', got %v", parsed["severity"])
	}

	if parsed["message"] != "http-request-panic-failure" {
		t.Errorf("Expected message 'http-request-panic-failure', got %v", parsed["message"])
	}

	errGroup, ok := parsed["error"].(map[string]any)
	if !ok {
		t.Fatalf("Expected error group in log output, got %v", parsed["error"])
	}
	if errGroup["err"] != "test panic message" {
		t.Errorf("Expected error.err 'test panic message', got %v", errGroup["err"])
	}
	if errGroup["stackTrace"] == nil {
		t.Errorf("Expected error.stackTrace to be present")
	}

	if parsed["path"] != "/panic" {
		t.Errorf("Expected path '/panic', got %v", parsed["path"])
	}
}

func TestSlogLogger(t *testing.T) {
	var buf bytes.Buffer
	handler := NewGCPHandlerWithWriter(&buf, slog.LevelInfo)
	slog.SetDefault(slog.New(handler))

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(CanonicalLogger())

	r.GET("/ping", func(c *gin.Context) {
		_ = clog.Run(c.Request.Context(), "get-ping", func(ctx context.Context) error {
			clog.Group(ctx, "request").Set("ping", true)
			c.String(http.StatusOK, "pong")
			return nil
		})
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/ping", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status code 200, got %d", w.Code)
	}

	var parsed map[string]any
	err := json.Unmarshal(buf.Bytes(), &parsed)
	if err != nil {
		t.Fatalf("Failed to unmarshal log output: %v, raw: %s", err, buf.String())
	}

	if parsed["severity"] != "INFO" {
		t.Errorf("Expected severity 'INFO', got %v", parsed["severity"])
	}

	if parsed["message"] != "get-ping-success" {
		t.Errorf("Expected message 'get-ping-success', got %v", parsed["message"])
	}

	if parsed["path"] != "/ping" {
		t.Errorf("Expected path '/ping', got %v", parsed["path"])
	}

	if parsed["method"] != "GET" {
		t.Errorf("Expected method 'GET', got %v", parsed["method"])
	}
}

func TestCanonicalLoggerWarnsOnSuccessfulResponse(t *testing.T) {
	var buf bytes.Buffer
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(CanonicalLogger())
	r.GET("/ping", func(c *gin.Context) {
		clog.Group(c.Request.Context(), "ping").Warning("optionalDataUnavailable", nil)
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	ctx := clog.NewContextWithLogger(req.Context(), slog.New(NewGCPHandlerWithWriter(&buf, slog.LevelInfo)))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req.WithContext(ctx))

	var event struct {
		Status   int
		Severity string
		Ping     struct{ Warnings []struct{ Code string } }
	}
	if err := json.Unmarshal(buf.Bytes(), &event); err != nil {
		t.Fatalf("expected one canonical event: %v", err)
	}
	if w.Code != http.StatusOK || event.Status != http.StatusOK || event.Severity != "WARNING" {
		t.Errorf("expected HTTP 200 with WARNING severity, got HTTP %d and %+v", w.Code, event)
	}
	if got := event.Ping.Warnings; len(got) != 1 || got[0].Code != "optionalDataUnavailable" {
		t.Errorf("unexpected warnings: %+v", got)
	}
}

func TestCanonicalLoggerOmitsSnapshotSearchText(t *testing.T) {
	var buf bytes.Buffer
	r := gin.New()
	r.Use(CanonicalLogger())
	r.GET("/snapshots", func(c *gin.Context) {
		if c.Query("search") != "private build" {
			t.Error("expected the handler to receive the search query")
		}
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/snapshots?search=private+build&perk=Opening+Shot&count=1", nil)
	ctx := clog.NewContextWithLogger(req.Context(), slog.New(NewGCPHandlerWithWriter(&buf, slog.LevelInfo)))
	r.ServeHTTP(httptest.NewRecorder(), req.WithContext(ctx))

	var event struct{ Path string }
	if err := json.Unmarshal(buf.Bytes(), &event); err != nil {
		t.Fatal(err)
	}
	if event.Path != "/snapshots?count=1" {
		t.Fatalf("logged path = %q, want /snapshots?count=1", event.Path)
	}
}

type sample500JSONResponse struct {
	Message string
}

type sample404JSONResponse struct {
	Message string
}

func TestGinStrictMiddleware(t *testing.T) {
	t.Run("typed 500 response records failure with message", func(t *testing.T) {
		var buf bytes.Buffer
		handler := NewGCPHandlerWithWriter(&buf, slog.LevelInfo)
		slog.SetDefault(slog.New(handler))

		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.ContextWithFallback = true
		r.Use(CanonicalLogger())

		type strictFunc func(*gin.Context, any) (any, error)
		mw := GinStrictMiddleware[strictFunc](func(c *gin.Context, req any) (any, error) {
			clog.Group(c, "request").Set("activityId", "act-123").Warning("activityMetadataUnavailable", nil)
			return sample500JSONResponse{Message: "no activity data"}, nil
		}, "GetActivity")

		r.GET("/activities/:id", func(c *gin.Context) {
			_, _ = mw(c, nil)
			c.Status(http.StatusInternalServerError)
		})

		w := httptest.NewRecorder()
		req, _ := http.NewRequest("GET", "/activities/act-123", nil)
		r.ServeHTTP(w, req)

		var parsed map[string]any
		if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
			t.Fatalf("Failed to unmarshal log output: %v", err)
		}
		if parsed["severity"] != "ERROR" {
			t.Errorf("Expected severity 'ERROR', got %v", parsed["severity"])
		}
		if parsed["message"] != "get-activity-failure" {
			t.Errorf("Expected message 'get-activity-failure', got %v", parsed["message"])
		}
		reqGroup, ok := parsed["request"].(map[string]any)
		if !ok || reqGroup["activityId"] != "act-123" {
			t.Errorf("Expected request.activityId 'act-123', got %v", parsed["request"])
		}
		warnings, _ := reqGroup["warnings"].([]any)
		if len(warnings) != 1 {
			t.Errorf("expected the warning to stay on the error event, got %v", warnings)
		}
	})

	t.Run("typed 404 response records handled success at WARNING level", func(t *testing.T) {
		var buf bytes.Buffer
		handler := NewGCPHandlerWithWriter(&buf, slog.LevelInfo)
		slog.SetDefault(slog.New(handler))

		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.ContextWithFallback = true
		r.Use(CanonicalLogger())

		type strictFunc func(*gin.Context, any) (any, error)
		mw := GinStrictMiddleware[strictFunc](func(c *gin.Context, req any) (any, error) {
			clog.Group(c, "request").Set("sessionId", "ses-404")
			return sample404JSONResponse{Message: "not found"}, nil
		}, "DeleteSession")

		r.DELETE("/sessions/:id", func(c *gin.Context) {
			_, _ = mw(c, nil)
			c.Status(http.StatusNotFound)
		})

		w := httptest.NewRecorder()
		req, _ := http.NewRequest("DELETE", "/sessions/ses-404", nil)
		r.ServeHTTP(w, req)

		var parsed map[string]any
		if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
			t.Fatalf("Failed to unmarshal log output: %v", err)
		}
		if parsed["severity"] != "WARNING" {
			t.Errorf("Expected severity 'WARNING', got %v", parsed["severity"])
		}
		if parsed["message"] != "delete-session-success" {
			t.Errorf("Expected message 'delete-session-success', got %v", parsed["message"])
		}
	})
}
