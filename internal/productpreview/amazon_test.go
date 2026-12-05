package productpreview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

const amazonFixturePath = "/Desk-Lamp/dp/B000000001"
const amazonFixtureHTML = `<span id="productTitle"> Desk &amp; <b>Reading</b> Lamp </span>
<span class="a-price"><span class="a-offscreen">$1.00</span></span>
<div id="corePrice_feature_div">
<span class="a-price a-text-price"><span class="a-offscreen">$1,399.99</span></span>
<span class="extra a-price"><span class="a-offscreen"> $1,299.95 </span></span>
</div><img id="landingImage" data-old-hires="/main.png?strip=3" src="/thumbnail.png">`

func TestAmazonExtraction(t *testing.T) {
	for _, test := range []struct {
		label, location, body, name, price, currency, image string
		robotCheck                                          bool
	}{
		{label: "ordinary", body: amazonFixtureHTML, name: "Desk & Reading Lamp", price: "1299.95", currency: "USD", image: "/main.png?strip=3"},
		{label: "src fallback", location: "https://amazon.com/gp/product/B000000001", body: `<span id="productTitle">Lamp</span><img id="landingImage" data-old-hires=" " src="/main.png">`, name: "Lamp", image: "/main.png"},
		{label: "structured data wins", body: `<script type="application/ld+json">{"@type":"Product","name":"Structured","offers":{"price":"12.50","priceCurrency":"CAD"},"image":"/structured.png"}</script>` + amazonFixtureHTML, name: "Structured", price: "12.50", currency: "CAD", image: "/structured.png"},
		{label: "metadata wins per field", body: `<meta property="og:title" content="Metadata"><meta property="og:image" content="/meta.png">` + amazonFixtureHTML, name: "Metadata", price: "1299.95", currency: "USD", image: "/meta.png"},
		{label: "malformed price", body: strings.Replace(amazonFixtureHTML, "$1,299.95", "$12,99.95", 1), name: "Desk & Reading Lamp", image: "/main.png?strip=3"},
		{label: "ambiguous price", body: strings.Replace(amazonFixtureHTML, `</div>`, `<span class="a-price"><span class="a-offscreen">$10.00</span></span></div>`, 1), name: "Desk & Reading Lamp", image: "/main.png?strip=3"},
		{label: "incomplete markup", body: `<span id="productTitle"`},
		{label: "inert markup", body: `<template>` + amazonFixtureHTML + `</template>`},
		{label: "robot check", robotCheck: true, body: `<meta property="og:title" content="Robot Check"><form action="/errors/validateCaptcha"><input id="captchacharacters"></form>` + amazonFixtureHTML},
		{label: "interstitial", body: `<title>Continue shopping</title><a href="/dp/B000000001">Continue</a>`},
		{label: "not a product path", location: "https://www.amazon.com/s", body: amazonFixtureHTML},
		{label: "not the US host", location: "https://www.amazon.ca" + amazonFixturePath, body: amazonFixtureHTML},
		{label: "suffix lookalike", location: "https://www.amazon.com.example" + amazonFixturePath, body: amazonFixtureHTML},
	} {
		t.Run(test.label, func(t *testing.T) {
			location := test.location
			if location == "" {
				location = "https://www.amazon.com" + amazonFixturePath
			}
			page, err := url.Parse(location)
			if err != nil {
				t.Fatal(err)
			}
			preview, imageRef, robotCheck := extract([]byte(test.body), page)
			if preview.Name != test.name || preview.Price != test.price || preview.Currency != test.currency || imageRef != test.image || robotCheck != test.robotCheck {
				t.Fatalf("preview = %+v, image reference = %q", preview, imageRef)
			}
		})
	}
}

func TestAmazonChallengeDiagnostics(t *testing.T) {
	var diagnostics bytes.Buffer
	originalLog := log.Writer()
	log.SetOutput(&diagnostics)
	t.Cleanup(func() { log.SetOutput(originalLog) })
	fetcher := fixtureFetcher(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Host == "a.co" && request.URL.Path == "/redirect" {
			http.Redirect(writer, request, "http://www.amazon.com/errors/fixture?strip=1", http.StatusFound)
			return
		}
		writer.Header().Set("Content-Type", "text/html")
		if request.URL.Path == "/plain" {
			fmt.Fprint(writer, `<title>Robot Check</title>`)
			return
		}
		fmt.Fprint(writer, `<meta property="og:image" content="/private.png"><form action="/errors/validateCaptcha"><input name="captchacharacters"></form>`)
	}, "a.co.", "www.amazon.com.")
	for _, test := range []struct {
		path, outcome, host string
		redirects           int
	}{
		{"/redirect", "robot_check", "www.amazon.com", 1},
		{"/short", "robot_check", "a.co", 0},
		{"/plain", "no_details", "a.co", 0},
	} {
		diagnostics.Reset()
		preview, err := fetcher.Fetch(t.Context(), "http://a.co"+test.path)
		logged := diagnostics.String()
		if err != nil || preview.Name != "" || len(preview.JPEG) != 0 ||
			!strings.Contains(logged, "outcome="+test.outcome+" ") ||
			!strings.Contains(logged, fmt.Sprintf("final_host=%q redirects=%d", test.host, test.redirects)) ||
			strings.Contains(logged, "private.png") || strings.Contains(logged, "strip=") || strings.Contains(logged, "validateCaptcha") {
			t.Fatalf("unexpected preview or diagnostics for %s", test.path)
		}
	}
}

func TestAmazonRedirectPreview(t *testing.T) {
	var fixture bytes.Buffer
	if err := png.Encode(&fixture, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	fetcher := fixtureFetcher(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Referer() != "" || request.Header.Get("Cookie") != "" || request.URL.RawQuery != "" || request.Header.Get("Authorization") != "" {
			t.Error("request contains unintended data")
		}
		switch request.Host + request.URL.Path {
		case "a.co/start":
			writer.Header().Set("Set-Cookie", "fixture=drop")
			http.Redirect(writer, request, "http://www.amazon.com"+amazonFixturePath+"?strip=2", http.StatusFound)
		case "www.amazon.com" + amazonFixturePath:
			writer.Header().Set("Content-Type", "text/html")
			fmt.Fprint(writer, "<!--", strings.Repeat("x", 1_450_000), "-->", amazonFixtureHTML)
		case "www.amazon.com/main.png":
			writer.Header().Set("Content-Type", "image/png")
			writer.Write(fixture.Bytes())
		case "www.amazon.com/dp/B000000002":
			writer.Header().Set("Content-Type", "text/html")
			fmt.Fprint(writer, `<span id="productTitle">Lamp</span><img id="landingImage" src="http://blocked.example/main.png">`)
		default:
			t.Errorf("unexpected request for %s%s", request.Host, request.URL.Path)
			http.NotFound(writer, request)
		}
	}, "a.co.", "www.amazon.com.")
	preview, err := fetcher.Fetch(t.Context(), "http://a.co/start?strip=1")
	if err != nil || preview.Name != "Desk & Reading Lamp" || preview.Price != "1299.95" || preview.Currency != "USD" || len(preview.JPEG) == 0 {
		t.Fatalf("preview = %q/%q/%q, JPEG bytes = %d, error = %v", preview.Name, preview.Price, preview.Currency, len(preview.JPEG), err)
	}
	preview, err = fetcher.Fetch(t.Context(), "http://www.amazon.com/dp/B000000002")
	if err != nil || preview.Name != "Lamp" || len(preview.JPEG) != 0 {
		t.Fatalf("blocked image preview = %+v, error = %v", preview, err)
	}
	lookup := fetcher.lookup
	fetcher.lookup = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		if host == "www.amazon.com." {
			return []netip.Addr{fixtureIP, netip.MustParseAddr("127.0.0.1")}, nil
		}
		return lookup(ctx, network, host)
	}
	if _, err := fetcher.Fetch(t.Context(), "http://a.co/start"); !errors.Is(err, ErrDestination) {
		t.Fatalf("blocked redirect error = %v", err)
	}
}

func TestAmazonResponseLimits(t *testing.T) {
	for _, test := range []struct {
		label, host, path string
		size              int
		gzip, length      bool
		want              error
	}{
		{label: "gzip ordinary", host: "www.amazon.com", path: amazonFixturePath, size: 1_450_000, gzip: true},
		{label: "declared wire oversize", host: "www.amazon.com", path: amazonFixturePath, size: maxAmazonHTML + 1, length: true, want: ErrUnavailable},
		{label: "streamed wire oversize", host: "www.amazon.com", path: amazonFixturePath, size: maxAmazonHTML + 1, want: ErrUnavailable},
		{label: "decoded oversize", host: "www.amazon.com", path: amazonFixturePath, size: maxAmazonHTML + 1, gzip: true, want: ErrUnavailable},
		{label: "Amazon nonproduct", host: "www.amazon.com", path: "/s", size: maxHTML + 1, want: ErrUnavailable},
		{label: "generic final host", host: "shop.example", path: amazonFixturePath, size: maxHTML + 1, want: ErrUnavailable},
		{label: "short URL HTML is not a product page", host: "a.co", path: "/s", size: maxHTML + 1, want: ErrUnavailable},
	} {
		t.Run(test.label, func(t *testing.T) {
			page := `<span id="productTitle">Lamp</span>`
			body := []byte(page + "<!--" + strings.Repeat("x", test.size-len(page)-7) + "-->")
			if test.gzip {
				body = gzipFixture(t, body)
			}
			fetcher := fixtureFetcher(t, func(writer http.ResponseWriter, request *http.Request) {
				if request.Host == "www.amazon.com" && request.URL.Path == "/dp/B000000002" {
					http.Redirect(writer, request, "http://"+test.host+test.path, http.StatusFound)
					return
				}
				writer.Header().Set("Content-Type", "text/html")
				if test.gzip {
					writer.Header().Set("Content-Encoding", "gzip")
				}
				if test.length {
					writer.Header().Set("Content-Length", fmt.Sprint(len(body)))
				} else {
					writer.(http.Flusher).Flush()
				}
				writer.Write(body)
			}, "a.co.", "www.amazon.com.")
			preview, err := fetcher.Fetch(t.Context(), "http://www.amazon.com/dp/B000000002")
			if !errors.Is(err, test.want) || test.want == nil && preview.Name != "Lamp" {
				t.Fatalf("preview = %+v, error = %v, want error %v", preview, err, test.want)
			}
		})
	}
}
