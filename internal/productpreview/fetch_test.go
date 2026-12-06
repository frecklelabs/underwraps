package productpreview

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPreviewFixture(t *testing.T) {
	var diagnostics bytes.Buffer
	originalLog := log.Writer()
	log.SetOutput(&diagnostics)
	t.Cleanup(func() { log.SetOutput(originalLog) })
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
	if _, err := fetcher.Fetch(t.Context(), "http://shop.example/private-missing?tracker=secret#fragment"); err != ErrUnavailable {
		t.Fatal("missing page did not return a fixed error")
	}
	lines := strings.Split(strings.TrimSpace(diagnostics.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `product_preview host="shop.example" status=200 bytes=`) ||
		!strings.Contains(lines[0], "outcome=read name=true price=true image=true image_status=200") ||
		!strings.Contains(lines[0], `final_host="cdn.example" redirects=1 reason=none image_reason=none`) ||
		!strings.Contains(lines[1], `product_preview host="shop.example" status=404 bytes=0 outcome=response_rejected name=false price=false image=false`) ||
		!strings.Contains(lines[1], `final_host="shop.example" redirects=0 reason=status`) {
		t.Fatal("missing safe preview diagnostics")
	}
	assertNoPrivatePreviewData(t, diagnostics.String())
}

func assertNoPrivatePreviewData(t *testing.T, logged string) {
	t.Helper()
	for _, private := range []string{"/start", "catalog", "photo.png", "private-missing", "strip=", "tracker", "secret", "fragment", "Desk Lamp", "29.90", "fixture=drop",
		"http://", "/private-", "lookup=", "other=", "initial-user", "initial-pass", "redirect-user", "redirect-pass", "redirect-section"} {
		if strings.Contains(logged, private) {
			t.Fatal("preview diagnostics included private request or response data")
		}
	}
}

func TestFetcherHostOnlyLog(t *testing.T) {
	var diagnostics bytes.Buffer
	originalLog, originalFlags, originalPrefix := log.Writer(), log.Flags(), log.Prefix()
	log.SetOutput(&diagnostics)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(originalLog)
		log.SetFlags(originalFlags)
		log.SetPrefix(originalPrefix)
	})
	const page = `<meta property="og:title" content="Desk Lamp">`
	for _, test := range []struct {
		name, authority, path string
		wantErr               error
		requests              int32
		imageOnly             bool
		wantLog               string
	}{
		{"success", "shop.example", "/private-item", nil, 1, false,
			fmt.Sprintf(`status=200 bytes=%d outcome=read name=true price=false image=false image_status=0 image_bytes=0 image_outcome=not_requested final_host="shop.example" redirects=0 reason=none image_reason=none`, len(page))},
		{"failure", "shop.example", "/private-missing", ErrUnavailable, 1, false,
			`status=404 bytes=0 outcome=response_rejected name=false price=false image=false image_status=0 image_bytes=0 image_outcome=not_requested final_host="shop.example" redirects=0 reason=status image_reason=none`},
		{"redirect", "shop.example", "/private-start", nil, 2, false,
			fmt.Sprintf(`status=200 bytes=%d outcome=read name=true price=false image=false image_status=0 image_bytes=0 image_outcome=not_requested final_host="cdn.example" redirects=1 reason=none image_reason=none`, len(page))},
		{"initial userinfo rejected", "initial-user:initial-pass@SHOP.EXAMPLE.:80", "/private-item", ErrDestination, 0, false,
			`status=0 bytes=0 outcome=invalid_destination name=false price=false image=false image_status=0 image_bytes=0 image_outcome=not_requested final_host="shop.example" redirects=0 reason=none image_reason=none`},
		{"redirect userinfo rejected", "shop.example", "/private-reject", ErrDestination, 1, false,
			`status=0 bytes=0 outcome=invalid_destination name=false price=false image=false image_status=0 image_bytes=0 image_outcome=not_requested final_host="shop.example" redirects=0 reason=none image_reason=none`},
		{"image failure", "shop.example", "/private-image", ErrUnavailable, 1, true, `status=404 bytes=0 outcome=response_rejected reason=status`},
		{"image userinfo rejected", "initial-user:initial-pass@shop.example", "/private-image", ErrDestination, 0, true, `status=0 bytes=0 outcome=invalid_destination reason=none`},
	} {
		t.Run(test.name, func(t *testing.T) {
			diagnostics.Reset()
			var requests atomic.Int32
			fetcher := fixtureFetcher(t, func(writer http.ResponseWriter, request *http.Request) {
				requests.Add(1)
				switch request.Host + request.URL.Path {
				case "shop.example/private-start":
					http.Redirect(writer, request, "http://cdn.example/private-target?other=value#redirect-section", http.StatusFound)
				case "shop.example/private-reject":
					http.Redirect(writer, request, "http://redirect-user:redirect-pass@cdn.example/private-target?other=value#redirect-section", http.StatusFound)
				case "shop.example/private-item", "cdn.example/private-target":
					writer.Header().Set("Content-Type", "text/html")
					fmt.Fprint(writer, page)
				default:
					http.NotFound(writer, request)
				}
			})
			lookup, event := fetcher.Fetch, "product_preview"
			if test.imageOnly {
				lookup, event = fetcher.FetchImage, "product_image"
			}
			preview, err := lookup(t.Context(), "http://"+test.authority+test.path+"?lookup=fixture#private-fragment")
			if err != test.wantErr || requests.Load() != test.requests || (err == nil && preview.Name != "Desk Lamp") {
				t.Fatalf("unexpected lookup: requests=%d error=%v", requests.Load(), err)
			}
			logged := diagnostics.String()
			assertNoPrivatePreviewData(t, logged)
			if logged != event+` host="shop.example" `+test.wantLog+"\n" {
				t.Fatal("lookup did not emit exactly one line with the expected safe diagnostics")
			}
		})
	}
}

func TestImageFailureDiagnostics(t *testing.T) {
	var diagnostics bytes.Buffer
	originalLog := log.Writer()
	log.SetOutput(&diagnostics)
	t.Cleanup(func() { log.SetOutput(originalLog) })
	for _, test := range []struct {
		name, outcome, reason string
		failure               error
	}{
		{"dial", "request_failed", "dial", errors.New("private dial text")},
		{"timeout", "request_failed", "timeout", context.DeadlineExceeded},
		{"tls", "request_failed", "tls", nil},
		{"status", "response_rejected", "status", nil},
		{"type", "response_rejected", "type", nil},
		{"size", "response_rejected", "size", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			diagnostics.Reset()
			fetcher := fixtureFetcher(t, func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/item" {
					writer.Header().Set("Content-Type", "text/html")
					scheme := "http"
					if test.name == "tls" {
						scheme = "https"
					}
					fmt.Fprintf(writer, `<meta property="og:title" content="Fixture"><meta property="og:image" content="%s://cdn.example/private.png?strip=1">`, scheme)
					return
				}
				switch test.name {
				case "type":
					writer.Header().Set("Content-Type", "text/html")
					fmt.Fprint(writer, "not an image")
				case "size":
					writer.Header().Set("Content-Type", "image/png")
					writer.Header().Set("Content-Length", "2097153")
					writer.WriteHeader(http.StatusOK)
				default:
					http.NotFound(writer, request)
				}
			})
			lookup := fetcher.lookup
			fetcher.lookup = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
				if host == "cdn.example." && test.failure != nil {
					return nil, test.failure
				}
				return lookup(ctx, network, host)
			}
			if test.name == "tls" {
				dial := fetcher.dial
				fetcher.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
					if address == net.JoinHostPort(fixtureIP.String(), "443") {
						address = net.JoinHostPort(fixtureIP.String(), "80")
					}
					return dial(ctx, network, address)
				}
			}
			preview, err := fetcher.Fetch(t.Context(), "http://shop.example/item")
			if err != nil || preview.Name != "Fixture" || len(preview.JPEG) != 0 {
				t.Fatalf("did not preserve partial preview: %+v, %v", preview, err)
			}
			logged := diagnostics.String()
			if !strings.Contains(logged, "image_outcome="+test.outcome+" ") ||
				!strings.Contains(logged, "image_reason="+test.reason) ||
				strings.Contains(logged, "cdn.example") || strings.Contains(logged, "private") || strings.Contains(logged, "strip=") {
				t.Fatal("missing fixed image diagnostic or leaked details")
			}
		})
	}
}

func TestDirectImageUsesPreviewImageRules(t *testing.T) {
	var fixture bytes.Buffer
	if err := png.Encode(&fixture, image.NewGray(image.Rect(0, 0, 640, 320))); err != nil {
		t.Fatal(err)
	}
	fetcher := fixtureFetcher(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Referer() != "" || request.URL.RawQuery != "" || request.Header.Get("Authorization") != "" {
			t.Error("image request forwarded private metadata")
		}
		switch request.URL.Path {
		case "/redirect":
			http.Redirect(writer, request, "http://cdn.example/photo?discard=value", http.StatusFound)
		case "/photo":
			writer.Header().Set("Content-Type", "image/png")
			_, _ = writer.Write(fixture.Bytes())
		case "/html":
			writer.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(writer, `<meta property="og:image" content="/photo">`)
		default:
			t.Error("unexpected image request")
		}
	})
	preview, err := fetcher.FetchImage(t.Context(), "http://shop.example/redirect?discard=value#fragment")
	config, jpegErr := jpeg.DecodeConfig(bytes.NewReader(preview.JPEG))
	if err != nil || jpegErr != nil || config.Width != 512 || config.Height != 256 || preview.Name != "" || preview.Price != "" {
		t.Fatalf("unexpected direct image: %+v, %v, %v", config, err, jpegErr)
	}
	if _, err := fetcher.FetchImage(t.Context(), "http://shop.example/html"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("image request accepted an HTML response")
	}
	if fetcher.Coverage() != (Coverage{}) {
		t.Fatal("image-only requests must not change product preview coverage")
	}
}

func TestPinnedHTTPSIdentity(t *testing.T) {
	const certifiedHost = "shop.example.com"
	const wrongHost = "shop.example.org"
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Host != certifiedHost || request.TLS.ServerName != certifiedHost {
			t.Errorf("unexpected HTTP host or TLS server name: %q, %q", request.Host, request.TLS.ServerName)
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)

	for _, test := range []struct {
		name, host string
		trust      bool
		want       error
	}{
		{name: "trusted matching hostname", host: certifiedHost, trust: true},
		{name: "trusted wrong hostname", host: wrongHost, trust: true, want: x509.HostnameError{}},
		{name: "untrusted matching hostname", host: certifiedHost, want: x509.UnknownAuthorityError{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fetcher, err := New(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			fetcher.allowAddress = fixtureAddressAllowed
			fetcher.lookup = func(_ context.Context, _, host string) ([]netip.Addr, error) {
				if host != test.host+"." {
					t.Errorf("unexpected absolute DNS name %q", host)
					return nil, ErrDestination
				}
				return []netip.Addr{fixtureIP}, nil
			}
			fetcher.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
				if address != net.JoinHostPort(fixtureIP.String(), "443") {
					t.Errorf("HTTPS dial not pinned: %s", address)
					return nil, ErrDestination
				}
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}
			transport := fetcher.transport()
			defer transport.CloseIdleConnections()
			if transport.TLSClientConfig == nil {
				transport.TLSClientConfig = &tls.Config{}
			}
			roots := x509.NewCertPool()
			if test.trust {
				roots.AddCert(server.Certificate())
			}
			transport.TLSClientConfig.RootCAs = roots
			client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+test.host+"/", nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := client.Do(request)
			if response != nil {
				defer response.Body.Close()
			}
			switch test.want.(type) {
			case x509.HostnameError:
				var hostnameError x509.HostnameError
				if !errors.As(err, &hostnameError) || hostnameError.Host != test.host {
					t.Fatalf("wanted certificate hostname error for %s, got %v", test.host, err)
				}
			case x509.UnknownAuthorityError:
				var authorityError x509.UnknownAuthorityError
				if !errors.As(err, &authorityError) {
					t.Fatalf("wanted certificate authority error, got %v", err)
				}
			default:
				if err != nil || response.StatusCode != http.StatusNoContent {
					t.Fatalf("trusted HTTPS fixture failed: %v, %v", response, err)
				}
			}
		})
	}
}

func TestOpenGraphAndAmbiguousOffers(t *testing.T) {
	preview, asset, _ := extract([]byte(`<meta property='og:title' content='Lamp &amp; shade'>
<meta property='og:image' content='/photo.png'><meta property='product:price:amount' content='14.00'>
<meta property='product:price:currency' content='USD'><meta property='product:price:currency' content='EUR'>
<script type='application/ld+json'>{"@type":"Product","name":"<b>Ignore</b>","offers":[{"price":1,"priceCurrency":"USD"},{"price":2,"priceCurrency":"EUR"}]}</script>`), nil)
	if preview.Name != "Lamp & shade" || preview.Price != "" || preview.Currency != "" || asset != "/photo.png" {
		t.Fatalf("unexpected fallback: %+v, %q", preview, asset)
	}
}

func TestMetadataFallbacks(t *testing.T) {
	for _, test := range []struct{ name, body, title, image, price, currency string }{
		{"unique metadata after mixed offers", `<meta property="product:price:amount" content="14.00">
<meta property="product:price:currency" content="USD">
<script type="application/ld+json">{"@type":"Product","offers":[{"price":1,"priceCurrency":"USD"},{"price":2,"priceCurrency":"EUR"}]}</script>`, "", "", "14.00", "USD"},
		{"alternate metadata", `<meta name="twitter:title" content="Table lamp"><meta name="twitter:image" content="/lamp.png">
<meta property="og:price:amount" content="14.00"><meta property="og:price:currency" content="USD">`, "Table lamp", "/lamp.png", "14.00", "USD"},
		{"existing metadata takes precedence", `<meta property="og:title" content="Lamp"><meta name="twitter:title" content="Table lamp">
<meta property="og:image" content="/og.png"><meta name="twitter:image" content="/twitter.png">
<meta property="product:price:amount" content="14.00"><meta property="product:price:currency" content="USD">
<meta property="og:price:amount" content="19"><meta property="og:price:currency" content="EUR">`, "Lamp", "/og.png", "14.00", "USD"},
		{"conflicting value stays ambiguous", `<meta property="product:price:amount" content="14.00">
<meta property="product:price:currency" content="USD"><meta property="product:price:currency" content="EUR">
<meta property="product:price:currency" content="USD">`, "", "", "", ""},
		{"price pairs stay separate", `<meta property="product:price:amount" content="14.00">
<meta property="og:price:currency" content="USD">`, "", "", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			preview, asset, _ := extract([]byte(test.body), nil)
			if preview.Name != test.title || asset != test.image || preview.Price != test.price || preview.Currency != test.currency {
				t.Fatalf("unexpected metadata: %+v, %q", preview, asset)
			}
		})
	}
}

func TestStructuredOfferPrice(t *testing.T) {
	for _, test := range []struct{ name, offers, price string }{
		{"lowest offer", `[{"@type":"Offer","price":10,"priceCurrency":"USD"},{"price":"9.99","priceCurrency":"USD"}]`, "9.99"},
		{"aggregate", `{"@type":"AggregateOffer","lowPrice":"14.00","highPrice":25,"priceCurrency":"USD"}`, "14.00"},
		{"precise", `[{"price":999999999999.0002,"priceCurrency":"USD"},{"price":999999999999.0001,"priceCurrency":"USD"}]`, "999999999999.0001"},
	} {
		t.Run(test.name, func(t *testing.T) {
			preview, _, _ := extract([]byte(`<script type="application/ld+json">{"@graph":[{"@type":"Product","offers":`+test.offers+`}]}</script>`), nil)
			if preview.Price != test.price || preview.Currency != "USD" {
				t.Fatalf("unexpected offer price: %+v", preview)
			}
		})
	}
}

func TestProductGroupVariant(t *testing.T) {
	body := []byte(`<script type="application/ld+json">{"@graph":[{"@type":"ProductGroup","name":"Lamp","image":"/lamp.png",
"offers":{"@type":"AggregateOffer","lowPrice":9,"priceCurrency":"USD"},"hasVariant":[
{"@type":"Product","url":"/blue","name":"Blue lamp","offers":{"price":12,"priceCurrency":"USD"}},
{"@type":"Product","url":"https://other.example/blue","name":"Other lamp"},
{"@type":"Product","url":"/red","name":"Red lamp"},{"@type":"Product","url":"/red","name":"Another lamp"},
{"@type":"Product","url":"/lamp?variant=1","name":"Query variant"},
{"@graph":[{"@type":"Product","url":"/nested","name":"Nested lamp","image":"/nested.png","offers":{"price":15,"priceCurrency":"USD"}}]}]}]}</script>`)
	for _, test := range []struct{ path, name, price string }{
		{"/blue", "Blue lamp", "12"},
		{"/red", "Lamp", "9"},
		{"/lamp", "Lamp", "9"},
		{"/nested", "Lamp", "9"},
	} {
		preview, asset, _ := extract(body, &url.URL{Scheme: "https", Host: "shop.example", Path: test.path})
		if preview.Name != test.name || preview.Price != test.price || preview.Currency != "USD" || asset != "/lamp.png" {
			t.Fatalf("%s: unexpected preview: %+v, %q", test.path, preview, asset)
		}
	}
}

func TestProductGroupVariantPrices(t *testing.T) {
	body := []byte(`<script type="application/ld+json">{"@type":"ProductGroup","name":"Shoes","hasVariant":[
{"@type":"Product","mpn":"AB1234-025","offers":{"price":170,"priceCurrency":"USD"}},
{"@type":"Product","mpn":"AB1234-025","offers":{"price":170,"priceCurrency":"USD"}},
{"@type":"Product","mpn":"AB1234-025"},
{"@type":"Product","mpn":"AB1234-999"},
{"@type":"Product","sku":"AB1234-100","offers":[{"price":140,"priceCurrency":"USD"},{"price":130,"priceCurrency":"USD"}]},
{"@type":"Product","offers":{"url":"/shoe/offer","price":150,"priceCurrency":"USD"}}
]}</script>`)
	for _, test := range []struct{ path, price string }{
		{"/shoe/AB1234-025", "170"},
		{"/shoe/AB1234-100", "130"},
		{"/shoe/offer", "150"},
		{"/shoe", "130"},
	} {
		preview, _, _ := extract(body, &url.URL{Scheme: "https", Host: "shop.example", Path: test.path})
		if preview.Price != test.price || preview.Currency != "USD" {
			t.Fatalf("%s: unexpected preview: %+v", test.path, preview)
		}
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

func TestFetchRejectsPrivateDNSBeforeDial(t *testing.T) {
	const host = "shop.example"
	for _, test := range []struct{ name, address string }{
		{"rfc1918_10", "10.0.0.1"},
		{"rfc1918_172", "172.16.0.1"},
		{"rfc1918_192", "192.168.0.1"},
		{"ipv4_loopback", "127.0.0.1"},
		{"ipv4_link_local", "169.254.1.1"},
		{"metadata", "169.254.169.254"},
		{"ipv6_unique_local", "fd00::1"},
		{"ipv6_loopback", "::1"},
		{"ipv6_link_local", "fe80::1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fetcher, err := New(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			address := netip.MustParseAddr(test.address)
			var lookups, dials atomic.Int32
			fetcher.lookup = func(_ context.Context, network, name string) ([]netip.Addr, error) {
				lookups.Add(1)
				if network != "ip" || name != host+"." {
					t.Errorf("unexpected synthetic lookup: %q %q", network, name)
				}
				return []netip.Addr{address}, nil
			}
			fetcher.dial = func(context.Context, string, string) (net.Conn, error) {
				dials.Add(1)
				return nil, ErrUnavailable
			}
			_, err = fetcher.Fetch(t.Context(), "https://"+host+"/product")
			if !errors.Is(err, ErrDestination) || lookups.Load() != 1 || dials.Load() != 0 {
				t.Fatalf("fetch: %v, lookups: %d, dial calls: %d; want destination refusal after one lookup and before any dial", err, lookups.Load(), dials.Load())
			}
		})
	}
}

func gzipFixture(t *testing.T, body []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func TestGzipHTML(t *testing.T) {
	var fixture bytes.Buffer
	compressor := gzip.NewWriter(&fixture)
	for _, test := range []struct {
		encoding, html     string
		truncate, trailing bool
		want               error
	}{
		{encoding: "gzip", html: `<meta property="og:title" content="Lamp">`},
		{encoding: "gzip", html: strings.Repeat("x", maxHTML+1), want: ErrUnavailable},
		{encoding: "gzip", truncate: true, want: ErrUnavailable},
		{encoding: "gzip", trailing: true, want: ErrUnavailable},
		{encoding: "gzip, identity", want: ErrUnavailable},
	} {
		fixture.Reset()
		compressor.Reset(&fixture)
		if _, err := compressor.Write([]byte(test.html)); err != nil {
			t.Fatal(err)
		}
		if err := compressor.Close(); err != nil {
			t.Fatal(err)
		}
		if test.truncate {
			fixture.Truncate(fixture.Len() - 1)
		}
		if test.trailing {
			member := bytes.Clone(fixture.Bytes())
			fixture.Write(bytes.Repeat(member, maxHTML/len(member)))
		}
		fetcher := fixtureFetcher(t, func(writer http.ResponseWriter, request *http.Request) {
			if got := request.Header.Get("Accept-Encoding"); got != "gzip" {
				t.Errorf("Accept-Encoding = %q", got)
			}
			writer.Header().Set("Content-Type", "text/html")
			writer.Header().Set("Content-Encoding", test.encoding)
			writer.(http.Flusher).Flush()
			writer.Write(fixture.Bytes())
		})
		preview, err := fetcher.Fetch(t.Context(), "http://shop.example/")
		if !errors.Is(err, test.want) || (test.want == nil && preview.Name != "Lamp") {
			t.Fatalf("encoding %q (truncate %t, trailing %t): preview = %+v, error = %v", test.encoding, test.truncate, test.trailing, preview, err)
		}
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

func fixtureFetcher(t *testing.T, handler http.HandlerFunc, extraHosts ...string) *Fetcher {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	fetcher, err := New([]string{"blocked.example"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fetcher.allowAddress = fixtureAddressAllowed
	fetcher.lookup = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "shop.example." && host != "cdn.example." && !slices.Contains(extraHosts, host) {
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
