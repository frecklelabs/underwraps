package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func TestPreviewHandlerRejectsWhenBothSlotsOccupied(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	handler := previewHandler(func(ctx context.Context, _ string) (productpreview.Preview, error) {
		started <- struct{}{}
		select {
		case <-ctx.Done():
			return productpreview.Preview{}, ctx.Err()
		case <-release:
			return productpreview.Preview{Name: "Fixture"}, nil
		}
	})
	send := func() <-chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/preview", strings.NewReader(`{"url":"https://product.example/"}`))
			request.Host = previewAddress
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			done <- response
		}()
		return done
	}
	first, second := send(), send()
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("two requests did not reach the fetcher concurrently")
		}
	}
	select {
	case response := <-send():
		if response.Code != http.StatusServiceUnavailable || response.Body.String() != "preview busy\n" || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected overload response: %d %q, headers %v", response.Code, response.Body, response.Header())
		}
	case <-started:
		t.Fatal("third request reached the fetcher while both slots were occupied")
	case <-ctx.Done():
		t.Fatal("third request waited for a slot instead of being rejected")
	}
	close(release)
	for _, done := range []<-chan *httptest.ResponseRecorder{first, second} {
		select {
		case response := <-done:
			if response.Code != http.StatusOK {
				t.Fatalf("admitted request returned %d", response.Code)
			}
		case <-ctx.Done():
			t.Fatal("admitted request did not finish after releasing the fetcher")
		}
	}
	select {
	case response := <-send():
		if response.Code != http.StatusOK {
			t.Fatalf("request after freeing slots returned %d", response.Code)
		}
	case <-ctx.Done():
		t.Fatal("request after freeing slots did not finish")
	}
}
