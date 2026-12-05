package main

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/frecklelabs/underwraps/internal/productpreview"
)

const previewAddress = "127.0.0.1:8081"
const previewTokenEnv = "UW_PREVIEW_CALLER_TOKEN"
const previewListenEnv = "UW_PREVIEW_LISTEN_ADDRESS"
const previewHostEnv = "UW_PREVIEW_SERVICE_HOST"

func previewEndpoint(listen, host string) (string, string, error) {
	if listen == "" && host == "" {
		return previewAddress, previewAddress, nil
	}
	if !productpreview.ValidServiceEndpoint(listen, host) {
		return "", "", errors.New("preview listener configuration invalid")
	}
	return listen, host, nil
}

type callerToken string

func parseCallerToken(raw string) (callerToken, error) {
	encoding := base64.RawURLEncoding.Strict()
	if len(raw) == encoding.EncodedLen(32) {
		decoded, err := encoding.DecodeString(raw)
		if err == nil && len(decoded) == 32 && encoding.EncodeToString(decoded) == raw {
			return callerToken(raw), nil
		}
	}
	return "", errors.New("preview caller credential missing or invalid")
}

func (token callerToken) authorizes(headers http.Header) bool {
	values := headers.Values("Authorization")
	if token == "" || len(values) != 1 {
		return false
	}
	presented, ok := strings.CutPrefix(values[0], "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(presented), []byte(token)) == 1
}

func main() {
	token, err := parseCallerToken(os.Getenv(previewTokenEnv))
	if err != nil {
		log.Fatal(err)
	}
	listen, host, err := previewEndpoint(os.Getenv(previewListenEnv), os.Getenv(previewHostEnv))
	if err != nil {
		log.Fatal(err)
	}
	fixtures, err := fixtureMode(os.Getenv(previewFixtureEnv), os.Getenv(previewEnvironmentEnv))
	if err != nil {
		log.Fatal(err)
	}
	type previewFetch func(context.Context, string) (productpreview.Preview, error)
	var fetchPage, fetchImage previewFetch
	if fixtures {
		fetcher, closeFetcher, err := productpreview.NewFixtureFetcher()
		if err != nil {
			log.Fatal("preview fixture initialization failed")
		}
		defer closeFetcher()
		fetchPage, fetchImage = fetcher.Fetch, fetcher.FetchImage
	} else {
		fetcher, err := productpreview.New(nil, nil)
		if err != nil {
			log.Fatal("preview initialization failed")
		}
		fetchPage, fetchImage = fetcher.Fetch, fetcher.FetchImage
	}
	server := &http.Server{
		Addr: listen, Handler: previewHandler(host, token, fetchPage, fetchImage),
		ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 3 * time.Second,
		WriteTimeout: 15 * time.Second, MaxHeaderBytes: 4096,
		ErrorLog: log.New(io.Discard, "", 0),
	}
	listener, err := productpreview.ListenIPv4(server.Addr)
	if err != nil {
		log.Fatal("preview listener stopped")
	}
	if err := server.Serve(listener); err != nil {
		log.Fatal("preview listener stopped")
	}
}

func previewHandler(host string, token callerToken, fetchPage, fetchImage func(context.Context, string) (productpreview.Preview, error)) http.Handler {
	slots := make(chan struct{}, 2)
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Cache-Control", "no-store")
		response.Header().Set("X-Content-Type-Options", "nosniff")
		fetch := fetchPage
		if request.URL.EscapedPath() == "/preview/image" {
			fetch = fetchImage
		} else if request.URL.EscapedPath() != "/preview" {
			fetch = nil
		}
		if request.Host != host || fetch == nil || request.URL.RawQuery != "" {
			http.Error(response, "not found", http.StatusNotFound)
			return
		}
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if request.Header.Get("Content-Type") != "application/json" || request.Header.Get("Origin") != "" {
			http.Error(response, "unsupported request", http.StatusUnsupportedMediaType)
			return
		}
		if !token.authorizes(request.Header) {
			response.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(response, "unauthorized", http.StatusUnauthorized)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(response, "preview busy", http.StatusServiceUnavailable)
			return
		}
		var input struct {
			URL string `json:"url"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(response, request.Body, 32<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || strings.TrimSpace(input.URL) == "" {
			http.Error(response, "invalid request", http.StatusBadRequest)
			return
		}
		preview, err := fetch(request.Context(), input.URL)
		switch {
		case errors.Is(err, productpreview.ErrDestination):
			http.Error(response, "destination not permitted", http.StatusBadRequest)
		case errors.Is(err, productpreview.ErrBusy):
			http.Error(response, "preview busy", http.StatusServiceUnavailable)
		case err != nil:
			http.Error(response, "preview unavailable", http.StatusBadGateway)
		default:
			response.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(response).Encode(struct {
				Name     string `json:"name,omitempty"`
				Price    string `json:"price,omitempty"`
				Currency string `json:"currency,omitempty"`
				JPEG     []byte `json:"jpeg,omitempty"`
			}{preview.Name, preview.Price, preview.Currency, preview.JPEG})
		}
	})
}
