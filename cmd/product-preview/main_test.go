package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/frecklelabs/underwraps/internal/productpreview"
)

func TestPreviewHandler(t *testing.T) {
	for _, test := range []struct {
		name, method, path, body, host, origin, contentType string
		failure                                             error
		status                                              int
		calls                                               int
	}{
		{name: "preview", calls: 1, status: 200},
		{name: "destination", calls: 1, failure: productpreview.ErrDestination, status: 400},
		{name: "busy", calls: 1, failure: productpreview.ErrBusy, status: 503},
		{name: "upstream", calls: 1, failure: errors.New("private upstream error"), status: 502},
		{name: "method", method: http.MethodGet, status: 405},
		{name: "query", path: "/preview?url=private", status: 404},
		{name: "host", host: "rebound.example", status: 404},
		{name: "browser", origin: "https://rebound.example", status: 415},
		{name: "media type", contentType: "text/plain", status: 415},
		{name: "unknown field", body: `{"url":"https://product.example/","private":"identity"}`, status: 400},
		{name: "trailing data", body: `{"url":"https://product.example/"}{}`, status: 400},
		{name: "oversize", body: `{"url":"` + strings.Repeat("p", 32<<10) + `"}`, status: 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			const product = "https://product.example/"
			if test.method == "" {
				test.method = http.MethodPost
			}
			if test.path == "" {
				test.path = "/preview"
			}
			if test.body == "" {
				test.body = `{"url":"` + product + `"}`
			}
			if test.host == "" {
				test.host = previewAddress
			}
			if test.contentType == "" {
				test.contentType = "application/json"
			}
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			request.Host = test.host
			request.Header.Set("Content-Type", test.contentType)
			request.Header.Set("Origin", test.origin)
			calls := 0
			response := httptest.NewRecorder()
			previewHandler(func(_ context.Context, raw string) (productpreview.Preview, error) {
				calls++
				if raw != product {
					t.Fatal("unexpected URL passed to fetcher")
				}
				return productpreview.Preview{Name: "Fixture", JPEG: []byte{1, 2, 3}}, test.failure
			}).ServeHTTP(response, request)
			if response.Code != test.status || calls != test.calls || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status %d, fetch calls %d, cache control %q", response.Code, calls, response.Header().Get("Cache-Control"))
			}
			if test.status == http.StatusOK {
				var payload map[string]string
				if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || len(payload) != 2 || payload["name"] != "Fixture" || payload["jpeg"] != "AQID" {
					t.Fatalf("unexpected preview: %s", response.Body)
				}
			} else if strings.Contains(response.Body.String(), "private") || strings.Contains(response.Body.String(), product) {
				t.Fatal("error echoed private input or upstream details")
			}
		})
	}
}
