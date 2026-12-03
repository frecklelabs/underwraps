package productpreview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestPreviewFixture(t *testing.T) {
	var fixture bytes.Buffer
	if err := png.Encode(&fixture, image.NewRGBA(image.Rect(0, 0, 640, 320))); err != nil {
		t.Fatal(err)
	}
	fetcher := fixtureFetcher(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Referer() != "" || request.Header.Get("Cookie") != "" || request.URL.RawQuery != "" {
			t.Error("request contains unintended data")
		}
		switch request.Host + request.URL.Path {
		case "shop.example/start":
			writer.Header().Set("Set-Cookie", "fixture=drop")
			http.Redirect(writer, request, "http://cdn.example/catalog/item?strip=1", http.StatusFound)
		case "cdn.example/catalog/item":
			writer.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(writer, `<meta property="og:title" content="Fallback"><script type="application/ld+json">
{"@graph":[{"@type":["https://schema.org/Product"],"name":"  Desk Lamp ","offers":{"price":29.90,"priceCurrency":"USD"},"image":"photo.png?strip=2"}]}</script>`)
		case "cdn.example/catalog/photo.png":
			writer.Header().Set("Content-Type", "image/png")
			writer.Write(fixture.Bytes())
		default:
			http.NotFound(writer, request)
		}
	})
	preview, err := fetcher.Fetch(t.Context(), "http://shop.example/start?strip=3#fragment")
	if err != nil || preview.Name != "Desk Lamp" || preview.Price != "29.90" || preview.Currency != "USD" {
		t.Fatalf("unexpected preview: %q, %q, %q, %v", preview.Name, preview.Price, preview.Currency, err)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(preview.JPEG))
	if err != nil || config.Width != 512 || config.Height != 256 || len(preview.JPEG) > 128<<10 {
		t.Fatalf("unexpected encoded image: %+v, %v", config, err)
	}
	if got := fetcher.Coverage(); got != (Coverage{1, 1, 1, 1}) {
		t.Fatalf("coverage = %+v", got)
	}
}

func TestOpenGraphAndAmbiguousOffers(t *testing.T) {
	preview, asset := extract([]byte(`<meta property='og:title' content='Lamp &amp; shade'>
<meta property='og:image' content='/photo.png'><meta property='product:price:amount' content='14.00'>
<meta property='product:price:currency' content='USD'><meta property='product:price:currency' content='EUR'>
<script type='application/ld+json'>{"@type":"Product","name":"<b>Ignore</b>","offers":[{"price":1,"priceCurrency":"USD"},{"price":2,"priceCurrency":"USD"}]}</script>`))
	if preview.Name != "Lamp & shade" || preview.Price != "" || preview.Currency != "" || asset != "/photo.png" {
		t.Fatalf("unexpected fallback: %+v, %q", preview, asset)
	}
}

func TestDestinationPolicy(t *testing.T) {
	fetcher, err := New([]string{"blocked.example"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"file:///page", "http://localhost/page", "https://user@shop.example/", "http://shop.example:443/", "http://127.0.0.1/", "https://[::1]/", "https://sub.Blocked.example./"} {
		if _, err := fetcher.Fetch(t.Context(), raw); !errors.Is(err, ErrDestination) {
			t.Errorf("did not reject %q: %v", raw, err)
		}
	}
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "192.0.2.1", "198.51.100.1", "203.0.113.1", "100.64.0.1", "169.254.1.1", "::1", "fc00::1", "fe80::1", "2001:db8::1", "3fff::1"} {
		if fetcher.public(netip.MustParseAddr(address)) {
			t.Errorf("nonpublic or configured-blocked address accepted: %s", address)
		}
	}
	fetcher.dial = func(context.Context, string, string) (net.Conn, error) {
		t.Error("dialed a forbidden DNS result")
		return nil, ErrUnavailable
	}
	fetcher.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{fixtureIP}, nil
	}
	if _, err := fetcher.Fetch(t.Context(), "http://shop.example/"); !errors.Is(err, ErrDestination) {
		t.Fatalf("production policy did not reject documentation address: %v", err)
	}
	fetcher.allowAddress = fixtureAddressAllowed
	fetcher.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{fixtureIP, netip.MustParseAddr("::ffff:127.0.0.1")}, nil
	}
	if _, err := fetcher.Fetch(t.Context(), "http://shop.example/"); !errors.Is(err, ErrDestination) {
		t.Fatalf("did not reject DNS answers: %v", err)
	}
}

func TestLimitsAndPartialPreview(t *testing.T) {
	fetcher := fixtureFetcher(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/html")
		switch request.URL.Path {
		case "/oversized":
			writer.(http.Flusher).Flush()
			fmt.Fprint(writer, strings.Repeat("x", maxHTML+1))
		case "/redirect":
			http.Redirect(writer, request, "/redirect", http.StatusFound)
		case "/blocked":
			http.Redirect(writer, request, "http://blocked.example/", http.StatusFound)
		case "/partial":
			fmt.Fprint(writer, `<meta property="og:title" content="Lamp"><meta property="og:image" content="/not-an-image">`)
		default:
			http.NotFound(writer, request)
		}
	})
	for path, want := range map[string]error{"/oversized": ErrUnavailable, "/redirect": ErrDestination, "/blocked": ErrDestination} {
		if _, err := fetcher.Fetch(t.Context(), "http://shop.example"+path); !errors.Is(err, want) {
			t.Errorf("%s error = %v, want %v", path, err, want)
		}
	}
	preview, err := fetcher.Fetch(t.Context(), "http://shop.example/partial")
	if err != nil || preview.Name != "Lamp" || len(preview.JPEG) != 0 {
		t.Fatalf("partial preview = %+v, %v", preview, err)
	}
	fetcher.slots <- struct{}{}
	fetcher.slots <- struct{}{}
	if _, err := fetcher.Fetch(t.Context(), "http://shop.example/"); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy error = %v", err)
	}
	if got := fetcher.Coverage(); got != (Coverage{4, 1, 0, 0}) {
		t.Fatalf("coverage = %+v", got)
	}
}

var fixtureIP = netip.MustParseAddr("192.0.2.1")

func fixtureAddressAllowed(address netip.Addr) bool {
	return address == fixtureIP
}

func fixtureFetcher(t *testing.T, handler http.HandlerFunc) *Fetcher {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	fetcher, err := New([]string{"blocked.example"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fetcher.allowAddress = fixtureAddressAllowed
	fetcher.lookup = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "shop.example." && host != "cdn.example." {
			t.Errorf("unexpected absolute DNS name %q", host)
			return nil, ErrDestination
		}
		return []netip.Addr{fixtureIP}, nil
	}
	fetcher.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != net.JoinHostPort(fixtureIP.String(), "80") {
			t.Errorf("dial not pinned: %s", address)
			return nil, ErrDestination
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return fetcher
}
