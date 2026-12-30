package httpadapter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestGinValidationErrorHandlerOwnerRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const securityErrMsg = "error in openapi3filter.SecurityRequirementsError: security requirements failed"

	cases := []struct {
		name       string
		route      string
		reqMethod  string
		reqTarget  string
		message    string
		inStatus   int
		wantStatus int
		wantMsg    string
	}{
		{
			name:       "restore security error maps to 401",
			route:      "/snapshots/:snapshotId/restore",
			reqMethod:  http.MethodPost,
			reqTarget:  "/snapshots/snap-a/restore",
			message:    securityErrMsg,
			inStatus:   http.StatusBadRequest,
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Authentication required",
		},
		{
			name:       "make-primary security error maps to 401",
			route:      "/snapshots/:snapshotId/make-primary",
			reqMethod:  http.MethodPost,
			reqTarget:  "/snapshots/snap-a/make-primary",
			message:    securityErrMsg,
			inStatus:   http.StatusBadRequest,
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Authentication required",
		},
		{
			name:       "focus security error maps to 401",
			route:      "/snapshots/:snapshotId/focus",
			reqMethod:  http.MethodPut,
			reqTarget:  "/snapshots/snap-a/focus",
			message:    securityErrMsg,
			inStatus:   http.StatusBadRequest,
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Authentication required",
		},
		{
			name:       "restore wrong method stays 400",
			route:      "/snapshots/:snapshotId/restore",
			reqMethod:  http.MethodGet,
			reqTarget:  "/snapshots/snap-a/restore",
			message:    securityErrMsg,
			inStatus:   http.StatusBadRequest,
			wantStatus: http.StatusBadRequest,
			wantMsg:    securityErrMsg,
		},
		{
			name:       "restore non-security validation error stays 400",
			route:      "/snapshots/:snapshotId/restore",
			reqMethod:  http.MethodPost,
			reqTarget:  "/snapshots/snap-a/restore",
			message:    "parameter invalid",
			inStatus:   http.StatusBadRequest,
			wantStatus: http.StatusBadRequest,
			wantMsg:    "parameter invalid",
		},
		{
			name:       "non-owner route stays 400",
			route:      "/snapshots/:snapshotId",
			reqMethod:  http.MethodGet,
			reqTarget:  "/snapshots/snap-a",
			message:    securityErrMsg,
			inStatus:   http.StatusBadRequest,
			wantStatus: http.StatusBadRequest,
			wantMsg:    securityErrMsg,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.Handle(tc.reqMethod, tc.route, func(c *gin.Context) {
				GinValidationErrorHandler(c, tc.message, tc.inStatus)
			})
			req := httptest.NewRequest(tc.reqMethod, tc.reqTarget, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body)
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if body["message"] != tc.wantMsg {
				t.Fatalf("message = %v, want %q", body["message"], tc.wantMsg)
			}
		})
	}
}
