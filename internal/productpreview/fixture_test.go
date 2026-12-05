package productpreview

import (
	"bytes"
	"context"
	"image/jpeg"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
)

func TestFixtureFetcher(t *testing.T) {
	fetcher, closeFetcher, err := NewFixtureFetcher()
	if err != nil {
		t.Fatal(err)
	}
	defer closeFetcher()
	ctx := context.Background()
	preview, err := fetcher.Fetch(ctx, fixtureOrigin+fixturePagePath)
	if err != nil || preview.Name != "Staging default image fixture" || preview.Currency != "USD" || preview.Price != "31.25" {
		t.Fatalf("fixture extraction failed: %v", err)
	}
	replacement, err := fetcher.FetchImage(ctx, fixtureOrigin+fixtureReplacementPath)
	if err != nil || bytes.Equal(preview.JPEG, replacement.JPEG) {
		t.Fatalf("fixture replacement failed: %v", err)
	}
	for _, asset := range [][]byte{preview.JPEG, replacement.JPEG} {
		if _, err := jpeg.Decode(bytes.NewReader(asset)); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{
		fixtureOrigin + fixtureEmbeddedPath, fixtureOrigin + fixturePagePath + "?", fixtureOrigin + fixturePagePath + "#",
		fixtureOrigin + "/%70roduct", fixtureOrigin + ":80/product", "https://" + fixtureHost + ":444/manual",
		"http://outside.example.invalid/product", "http://127.0.0.1/product",
	} {
		if _, err := fetcher.Fetch(ctx, raw); err != ErrDestination {
			t.Errorf("page admitted %q: %v", raw, err)
		}
		if _, err := fetcher.FetchImage(ctx, raw); err != ErrDestination {
			t.Errorf("image admitted %q: %v", raw, err)
		}
	}
}

func TestFixtureTransportDoesNotFollowRedirectOrRetry(t *testing.T) {
	paths := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		paths <- request.RequestURI
		if request.URL.Path == fixturePagePath {
			http.Redirect(response, request, fixtureEmbeddedPath, http.StatusFound)
			return
		}
		connection, _, err := http.NewResponseController(response).Hijack()
		if err == nil {
			_ = connection.Close()
		}
	}))
	defer server.Close()
	t.Setenv("HTTP_PROXY", "http://outside.example.invalid")
	client := fixtureClient(server.Listener.Addr().(*net.TCPAddr).Port)
	page, _ := url.Parse(fixtureOrigin + fixturePagePath)
	var stats resourceStats
	if _, _, err := readResource(t.Context(), client, page, 4096, &stats, "text/html"); err != ErrUnavailable || stats.status != http.StatusFound || stats.redirects != 0 {
		t.Fatalf("redirect handling: status=%d redirects=%d error=%v", stats.status, stats.redirects, err)
	}
	if response, err := client.Get(fixtureOrigin + fixtureReplacementPath); err == nil {
		response.Body.Close()
		t.Error("dropped connection did not fail")
	}
	for _, target := range []string{fixtureOrigin + "/other", fixtureOrigin + fixtureEmbeddedPath + "?", "http://outside.example.invalid/product"} {
		if response, err := client.Get(target); err == nil {
			response.Body.Close()
			t.Errorf("transport admitted %q", target)
		}
	}
	var got []string
	for len(paths) != 0 {
		got = append(got, <-paths)
	}
	if want := []string{fixturePagePath, fixtureReplacementPath}; !slices.Equal(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
}
