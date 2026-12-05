package productpreview

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const fixtureHost = "preview.example.invalid"
const fixtureOrigin = "http://" + fixtureHost
const fixturePagePath = "/product"
const fixtureEmbeddedPath = "/embedded.jpg"
const fixtureReplacementPath = "/replacement.jpg"
const fixtureHTML = `<!doctype html><script type="application/ld+json">{"@type":"Product","name":"Staging default image fixture","image":"/embedded.jpg","offers":{"price":"31.25","priceCurrency":"USD"}}</script>`

type FixtureFetcher struct {
	client *http.Client
}

func NewFixtureFetcher() (*FixtureFetcher, func(), error) {
	embedded, err := fixtureJPEG(80)
	if err != nil {
		return nil, nil, err
	}
	replacement, err := fixtureJPEG(210)
	if err != nil {
		return nil, nil, err
	}
	listener, err := ListenIPv4("127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	server := &http.Server{
		Handler:           fixtureHandler(embedded, replacement),
		ReadHeaderTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second,
		MaxHeaderBytes: 4096, ErrorLog: log.New(io.Discard, "", 0),
	}
	go func() { _ = server.Serve(listener) }()
	return &FixtureFetcher{client: fixtureClient(listener.Addr().(*net.TCPAddr).Port)}, func() {
		_ = listener.Close()
		_ = server.Close()
	}, nil
}

func fixturePathAllowed(path string) bool {
	return path == fixturePagePath || path == fixtureEmbeddedPath || path == fixtureReplacementPath
}

func fixtureClient(port int) *http.Client {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	return &http.Client{
		Transport: fixtureTransport{&http.Transport{
			DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
				if network != "tcp" || target != fixtureHost+":80" {
					return nil, ErrDestination
				}
				return (&net.Dialer{}).DialContext(ctx, "tcp4", address)
			},
			DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 4096,
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       2 * time.Second,
	}
}

type fixtureTransport struct {
	transport *http.Transport
}

func (transport fixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	path := request.URL.Path
	if request.Method != http.MethodGet || !fixturePathAllowed(path) || request.URL.String() != fixtureOrigin+path || request.Host != fixtureHost {
		return nil, ErrDestination
	}
	return transport.transport.RoundTrip(request)
}

func fixtureHandler(embedded, replacement []byte) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Host != fixtureHost || request.Method != http.MethodGet || !fixturePathAllowed(request.RequestURI) {
			http.NotFound(response, request)
			return
		}
		if request.RequestURI == fixturePagePath {
			response.Header().Set("Content-Type", "text/html")
			_, _ = response.Write([]byte(fixtureHTML))
			return
		}
		response.Header().Set("Content-Type", "image/jpeg")
		if request.RequestURI == fixtureEmbeddedPath {
			_, _ = response.Write(embedded)
		} else {
			_, _ = response.Write(replacement)
		}
	})
}

func fixtureJPEG(shade uint8) ([]byte, error) {
	canvas := image.NewGray(image.Rect(0, 0, 32, 32))
	for pixel := range canvas.Pix {
		canvas.Pix[pixel] = shade
	}
	var encoded bytes.Buffer
	err := jpeg.Encode(&encoded, canvas, nil)
	return encoded.Bytes(), err
}

func (fetcher *FixtureFetcher) Fetch(ctx context.Context, raw string) (preview Preview, err error) {
	var pageStats, imageStats resourceStats
	allowed := raw == fixtureOrigin+fixturePagePath
	defer func() {
		log.Printf("preview_fixture page=true allowed=%t ok=%t page_status=%d embedded_status=%d", allowed, err == nil, pageStats.status, imageStats.status)
	}()
	if !allowed {
		return Preview{}, ErrDestination
	}
	target, _ := url.Parse(raw)
	body, page, err := readResource(ctx, fetcher.client, target, 4096, &pageStats, "text/html")
	if err != nil {
		return Preview{}, err
	}
	preview, imageRef, robotCheck := extract(body, page)
	if robotCheck || imageRef != fixtureEmbeddedPath {
		return Preview{}, ErrUnavailable
	}
	asset := page.ResolveReference(&url.URL{Path: imageRef})
	preview.JPEG, err = readImage(ctx, fetcher.client, asset, &imageStats)
	return preview, err
}

func (fetcher *FixtureFetcher) FetchImage(ctx context.Context, raw string) (preview Preview, err error) {
	var stats resourceStats
	allowed := raw == fixtureOrigin+fixtureReplacementPath
	defer func() {
		log.Printf("preview_fixture page=false allowed=%t ok=%t replacement_status=%d", allowed, err == nil, stats.status)
	}()
	if !allowed {
		return Preview{}, ErrDestination
	}
	asset, _ := url.Parse(raw)
	preview.JPEG, err = readImage(ctx, fetcher.client, asset, &stats)
	return preview, err
}
