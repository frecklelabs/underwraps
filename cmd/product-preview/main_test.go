package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/frecklelabs/underwraps/internal/productpreview"
)

func fixtureCallerToken(t *testing.T) callerToken {
	t.Helper()
	token, err := parseCallerToken(base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("f", 32))))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestPreviewEndpoint(t *testing.T) {
	for _, test := range []struct {
		name, listen, host, wantListen, wantHost string
	}{
		{name: "default loopback", wantListen: previewAddress, wantHost: previewAddress},
		{name: "explicit bind", listen: "0.0.0.0:8081", host: "preview.example", wantListen: "0.0.0.0:8081", wantHost: "preview.example"},
		{name: "listen only", listen: "0.0.0.0:8081"},
		{name: "host only", host: "preview.example"},
		{name: "implicit wildcard", listen: ":8081", host: "preview.example"},
		{name: "listen hostname", listen: "localhost:8081", host: "preview.example"},
		{name: "listen IPv6", listen: "[::]:8081", host: "preview.example"},
		{name: "zero port", listen: "0.0.0.0:0", host: "preview.example"},
		{name: "host port", listen: "0.0.0.0:8081", host: "preview.example:80"},
		{name: "host IP", listen: "0.0.0.0:8081", host: "127.0.0.1"},
		{name: "host wildcard", listen: "0.0.0.0:8081", host: "*.example"},
		{name: "host empty label", listen: "0.0.0.0:8081", host: "preview..example"},
		{name: "host too long", listen: "0.0.0.0:8081", host: strings.Repeat("a", 64)},
	} {
		t.Run(test.name, func(t *testing.T) {
			listen, host, err := previewEndpoint(test.listen, test.host)
			if listen != test.wantListen || host != test.wantHost {
				t.Fatalf("unexpected endpoint %q, %q", listen, host)
			}
			if test.wantListen == "" {
				if err == nil || err.Error() != "preview listener configuration invalid" {
					t.Fatal("expected fixed configuration error")
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestParseCallerTokenRejectsInvalidConfiguration(t *testing.T) {
	valid := string(fixtureCallerToken(t))
	for name, value := range map[string]string{
		"missing": "", "short": valid[:42], "padded": valid + "=",
		"whitespace": valid[:42] + "\n", "invalid alphabet": "!" + valid[1:],
		"noncanonical trailing bits": valid[:42] + "h",
	} {
		t.Run(name, func(t *testing.T) {
			token, err := parseCallerToken(value)
			if token != "" || err == nil || err.Error() != "preview caller credential missing or invalid" {
				t.Fatal("expected a fixed configuration error and no token")
			}
		})
	}
}

type unreadablePreviewBody struct{ t *testing.T }

func (body unreadablePreviewBody) Read([]byte) (int, error) {
	body.t.Fatal("unauthorized request body was read")
	return 0, errors.New("unexpected body read")
}

func TestPreviewHandlerRejectsUnauthorizedBeforeReadingBody(t *testing.T) {
	token := fixtureCallerToken(t)
	validHeader := "Bearer " + string(token)
	wrongHeader := "Bearer " + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("g", 32)))
	for _, test := range []struct {
		name    string
		token   callerToken
		headers []string
	}{
		{name: "missing", token: token},
		{name: "empty", token: token, headers: []string{"Bearer "}},
		{name: "wrong token", token: token, headers: []string{wrongHeader}},
		{name: "wrong scheme", token: token, headers: []string{"Basic " + string(token)}},
		{name: "duplicate", token: token, headers: []string{validHeader, validHeader}},
		{name: "combined", token: token, headers: []string{validHeader + ", " + wrongHeader}},
		{name: "unconfigured handler", headers: []string{validHeader}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/preview", unreadablePreviewBody{t})
			request.Host = previewAddress
			request.Header.Set("Content-Type", "application/json")
			for _, header := range test.headers {
				request.Header.Add("Authorization", header)
			}
			response := httptest.NewRecorder()
			previewHandler(previewAddress, test.token, func(context.Context, string) (productpreview.Preview, error) {
				t.Fatal("unauthorized request reached the fetcher")
				return productpreview.Preview{}, nil
			}, nil).ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized || response.Body.String() != "unauthorized\n" ||
				response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatal("expected the fixed no-store unauthorized response")
			}
		})
	}
}

func TestPreviewHandler(t *testing.T) {
	token := fixtureCallerToken(t)
	for _, test := range []struct {
		name, method, path, body, host, origin, contentType string
		serviceHost                                         string
		unauthenticated                                     bool
		failure                                             error
		status                                              int
		calls                                               int
	}{
		{name: "preview", calls: 1, status: 200},
		{name: "image", path: "/preview/image", calls: 1, status: 200},
		{name: "image requires bearer", path: "/preview/image", unauthenticated: true, status: 401},
		{name: "service host", host: "preview.example", serviceHost: "preview.example", calls: 1, status: 200},
		{name: "service host requires bearer", host: "preview.example", serviceHost: "preview.example", unauthenticated: true, status: 401},
		{name: "service rejects loopback host", serviceHost: "preview.example", status: 404},
		{name: "service host must match exactly", host: "preview.example:80", serviceHost: "preview.example", status: 404},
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
			if test.serviceHost == "" {
				test.serviceHost = previewAddress
			}
			if test.contentType == "" {
				test.contentType = "application/json"
			}
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			request.Host = test.host
			request.Header.Set("Content-Type", test.contentType)
			request.Header.Set("Origin", test.origin)
			if !test.unauthenticated {
				request.Header.Set("Authorization", "Bearer "+string(token))
			}
			calls := 0
			response := httptest.NewRecorder()
			fetch := func(raw string) {
				calls++
				if raw != product {
					t.Fatal("unexpected URL passed to fetcher")
				}
			}
			previewHandler(test.serviceHost, token, func(_ context.Context, raw string) (productpreview.Preview, error) {
				fetch(raw)
				return productpreview.Preview{Name: "Fixture", JPEG: []byte{1, 2, 3}}, test.failure
			}, func(_ context.Context, raw string) (productpreview.Preview, error) {
				fetch(raw)
				return productpreview.Preview{JPEG: []byte{1, 2, 3}}, test.failure
			}).ServeHTTP(response, request)
			if response.Code != test.status || calls != test.calls || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status %d, fetch calls %d, cache control %q", response.Code, calls, response.Header().Get("Cache-Control"))
			}
			if test.status == http.StatusOK {
				var payload map[string]string
				wantName, wantCount := "Fixture", 2
				if test.path == "/preview/image" {
					wantName, wantCount = "", 1
				}
				if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || len(payload) != wantCount || payload["name"] != wantName || payload["jpeg"] != "AQID" {
					t.Fatalf("unexpected preview: %s", response.Body)
				}
			} else if strings.Contains(response.Body.String(), "private") || strings.Contains(response.Body.String(), product) {
				t.Fatal("error echoed private input or upstream details")
			}
		})
	}
}

func TestPreviewHandlerRejectsWhenBothSlotsOccupied(t *testing.T) {
	token := fixtureCallerToken(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	handler := previewHandler(previewAddress, token, func(ctx context.Context, _ string) (productpreview.Preview, error) {
		started <- struct{}{}
		select {
		case <-ctx.Done():
			return productpreview.Preview{}, ctx.Err()
		case <-release:
			return productpreview.Preview{Name: "Fixture"}, nil
		}
	}, nil)
	send := func(authenticated bool) <-chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/preview", strings.NewReader(`{"url":"https://product.example/"}`))
			request.Host = previewAddress
			request.Header.Set("Content-Type", "application/json")
			if authenticated {
				request.Header.Set("Authorization", "Bearer "+string(token))
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			done <- response
		}()
		return done
	}
	first, second := send(true), send(true)
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("two requests did not reach the fetcher concurrently")
		}
	}
	select {
	case response := <-send(false):
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("unauthorized request during saturation returned %d", response.Code)
		}
	case <-started:
		t.Fatal("unauthorized request reached the fetcher")
	case <-ctx.Done():
		t.Fatal("unauthorized request waited for a slot")
	}
	select {
	case response := <-send(true):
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
	case response := <-send(true):
		if response.Code != http.StatusOK {
			t.Fatalf("request after freeing slots returned %d", response.Code)
		}
	case <-ctx.Done():
		t.Fatal("request after freeing slots did not finish")
	}
}
