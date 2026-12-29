package main

import (
 "net/http"
 "net/http/httptest"
 "strings"
 "testing"
 "github.com/CallTag/backend/route"
)

func TestAdminPanelPublicShellHasNoPrivateData(t *testing.T) {
	paths := []string{
		"/admin",
		"/admin/login",
		"/admin/assets/admin.js",
		"/admin/assets/admin.css",
		"/admin/assets/calltag-logo.png",
		"/admin/assets/favicon.png",
		"/admin/assets/fonts/fonts.css",
		"/admin/assets/fonts/funnel-sans-400-600.woff2",
	}
	for _, path := range paths {
		rec := httptest.NewRecorder()
		route.URL(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("unsafe headers %s: %v", path, rec.Header())
		}
		if strings.Contains(rec.Header().Get("Content-Type"), "text/html") && !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
			t.Fatal("missing CSP")
		}
	}

	unknown := httptest.NewRecorder()
	route.URL(unknown, httptest.NewRequest(http.MethodGet, "/admin/assets/tidak-ada.txt", nil))
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown asset, got %d", unknown.Code)
	}
}
