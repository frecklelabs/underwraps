package productpreview

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/frecklelabs/underwraps/internal/imagecopy"
)

const (
	maxURL        = 4096
	maxHTML       = 1 << 20
	maxAmazonHTML = 2 << 20
	maxImage      = 2 << 20
)

var (
	ErrDestination = errors.New("product destination not permitted")
	ErrUnavailable = errors.New("product preview unavailable")
	ErrBusy        = errors.New("product preview busy")
	errDial        = errors.New("product connection failed")
)

type Preview struct {
	Name     string
	Price    string
	Currency string
	JPEG     []byte
}

type Coverage struct {
	Attempts, Name, Price, Image uint64
}

type Fetcher struct {
	denied                       []string
	blocked                      []netip.Prefix
	lookup                       func(context.Context, string, string) ([]netip.Addr, error)
	dial                         func(context.Context, string, string) (net.Conn, error)
	allowAddress                 func(netip.Addr) bool
	slots                        chan struct{}
	attempts, name, price, image atomic.Uint64
}

// New creates one shared fetcher for a standalone process. Additional blocked
// prefixes and host (including subdomain) denials come from private configuration.
func New(denied []string, blocked []netip.Prefix) (*Fetcher, error) {
	fetcher := &Fetcher{
		blocked: append([]netip.Prefix(nil), blocked...),
		lookup:  net.DefaultResolver.LookupNetIP,
		dial:    (&net.Dialer{}).DialContext,
		slots:   make(chan struct{}, 2),
	}
	for _, host := range denied {
		host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if !validHost(host) {
			return nil, ErrDestination
		}
		fetcher.denied = append(fetcher.denied, host)
	}
	for _, prefix := range fetcher.blocked {
		if !prefix.IsValid() || prefix.Addr().Is4In6() {
			return nil, ErrDestination
		}
	}
	fetcher.allowAddress = fetcher.public
	return fetcher, nil
}

func (fetcher *Fetcher) Coverage() Coverage {
	return Coverage{fetcher.attempts.Load(), fetcher.name.Load(), fetcher.price.Load(), fetcher.image.Load()}
}

func (fetcher *Fetcher) transport() *http.Transport {
	return &http.Transport{
		DialContext: fetcher.dialPublic, DisableKeepAlives: true,
		DisableCompression: true, MaxResponseHeaderBytes: 32 << 10,
	}
}

func (fetcher *Fetcher) Fetch(ctx context.Context, raw string) (Preview, error) {
	return fetcher.fetch(ctx, raw, false)
}

func (fetcher *Fetcher) FetchImage(ctx context.Context, raw string) (Preview, error) {
	return fetcher.fetch(ctx, raw, true)
}

func (fetcher *Fetcher) fetch(ctx context.Context, raw string, imageOnly bool) (Preview, error) {
	if len(raw) > maxURL {
		return Preview{}, ErrDestination
	}
	target, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Preview{}, ErrDestination
	}
	hadUserInfo := target.User != nil
	target.User = nil
	if fetcher.normalize(target) != nil {
		return Preview{}, ErrDestination
	}
	if !hadUserInfo {
		select {
		case fetcher.slots <- struct{}{}:
			defer func() { <-fetcher.slots }()
		default:
			return Preview{}, ErrBusy
		}
	}
	var pageStats, imageStats resourceStats
	var preview Preview
	if imageOnly {
		defer func() {
			log.Printf("product_image host=%q status=%d bytes=%d outcome=%s reason=%s",
				target.Hostname(), imageStats.status, imageStats.bytes, imageStats.outcome, imageStats.reason)
		}()
	} else {
		defer func() {
			log.Printf("product_preview host=%q status=%d bytes=%d outcome=%s name=%t price=%t image=%t image_status=%d image_bytes=%d image_outcome=%s final_host=%q redirects=%d reason=%s image_reason=%s",
				target.Hostname(), pageStats.status, pageStats.bytes, pageStats.outcome, preview.Name != "", preview.Price != "", len(preview.JPEG) != 0,
				imageStats.status, imageStats.bytes, imageStats.outcome, pageStats.finalHost, pageStats.redirects, pageStats.reason, imageStats.reason)
		}()
		imageStats.outcome = "not_requested"
		imageStats.reason = "none"
	}
	if hadUserInfo {
		if imageOnly {
			imageStats = resourceStats{outcome: "invalid_destination", reason: "none"}
		} else {
			pageStats = resourceStats{outcome: "invalid_destination", finalHost: target.Hostname(), reason: "none"}
		}
		return Preview{}, ErrDestination
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := &http.Client{Transport: fetcher.transport(), CheckRedirect: func(request *http.Request, prior []*http.Request) error {
		if len(prior) > 2 {
			return ErrDestination
		}
		request.Header.Del("Referer")
		return fetcher.normalize(request.URL)
	}}
	if imageOnly {
		preview.JPEG, err = readImage(ctx, client, target, &imageStats)
		return preview, err
	}
	fetcher.attempts.Add(1)
	body, page, err := readResource(ctx, client, target, maxHTML, &pageStats, "text/html")
	if err != nil {
		return Preview{}, err
	}
	preview, imageRef, robotCheck := extract(body, page)
	if robotCheck {
		pageStats.outcome = "robot_check"
		return Preview{}, nil
	}
	if imageRef != "" {
		imageStats.outcome = "invalid_destination"
		if ctx.Err() != nil {
			imageStats.outcome = "not_requested"
			imageStats.reason = requestFailure(ctx.Err(), false)
		} else if asset, err := page.Parse(imageRef); err == nil && fetcher.normalize(asset) == nil {
			preview.JPEG, _ = readImage(ctx, client, asset, &imageStats)
		}
	}
	if preview.Name != "" {
		fetcher.name.Add(1)
	}
	if preview.Price != "" {
		fetcher.price.Add(1)
	}
	if len(preview.JPEG) != 0 {
		fetcher.image.Add(1)
	}
	if preview.Name == "" && preview.Price == "" && len(preview.JPEG) == 0 {
		pageStats.outcome = "no_details"
	}
	return preview, nil
}

func readImage(ctx context.Context, client *http.Client, asset *url.URL, stats *resourceStats) ([]byte, error) {
	body, _, err := readResource(ctx, client, asset, maxImage, stats, "image/jpeg", "image/png")
	if err != nil {
		return nil, err
	}
	clean := imagecopy.JPEG(ctx, body)
	if len(clean) == 0 {
		stats.outcome = "image_rejected"
		stats.reason = "decode"
		if ctx.Err() != nil {
			stats.reason = requestFailure(ctx.Err(), false)
		}
		return nil, ErrUnavailable
	}
	return clean, nil
}

type resourceStats struct {
	status, redirects          int
	bytes                      int64
	outcome, finalHost, reason string
}

func requestFailure(err error, tlsFailed bool) string {
	var networkError net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &networkError) && networkError.Timeout():
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case tlsFailed:
		return "tls"
	case errors.Is(err, errDial):
		return "dial"
	default:
		return "transport"
	}
}

func readResource(ctx context.Context, client *http.Client, target *url.URL, limit int64, stats *resourceStats, mediaTypes ...string) ([]byte, *url.URL, error) {
	stats.reason = "none"
	stats.finalHost = target.Hostname()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		stats.outcome = "invalid_destination"
		return nil, nil, ErrDestination
	}
	request.Header.Set("Accept", strings.Join(mediaTypes, ", "))
	request.Header.Set("User-Agent", "UnderWraps-ProductPreview/1")
	htmlRequest := len(mediaTypes) == 1 && mediaTypes[0] == "text/html"
	if htmlRequest {
		request.Header.Set("Accept-Encoding", "gzip")
	}
	var tlsFailed atomic.Bool
	request = request.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) { tlsFailed.Store(err != nil) },
	}))
	resourceClient := *client
	resourceClient.CheckRedirect = func(next *http.Request, prior []*http.Request) error {
		if err := client.CheckRedirect(next, prior); err != nil {
			return err
		}
		stats.finalHost = next.URL.Hostname()
		stats.redirects++
		return nil
	}
	response, err := resourceClient.Do(request)
	if err != nil {
		if errors.Is(err, ErrDestination) {
			stats.outcome = "invalid_destination"
			return nil, nil, ErrDestination
		}
		stats.outcome = "request_failed"
		stats.reason = requestFailure(err, tlsFailed.Load())
		return nil, nil, ErrUnavailable
	}
	defer response.Body.Close()
	stats.status = response.StatusCode
	stats.outcome = "response_rejected"
	contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if htmlRequest && contentType == "text/html" && amazonProductPage(response.Request.URL) {
		limit = maxAmazonHTML
	}
	matched := false
	for _, mediaType := range mediaTypes {
		matched = matched || contentType == mediaType
	}
	switch {
	case response.StatusCode != http.StatusOK:
		stats.reason = "status"
		return nil, nil, ErrUnavailable
	case !matched:
		stats.reason = "type"
		return nil, nil, ErrUnavailable
	case response.ContentLength > limit:
		stats.reason = "size"
		return nil, nil, ErrUnavailable
	}
	wire := &io.LimitedReader{R: response.Body, N: limit + 1}
	defer func() { stats.bytes = limit + 1 - wire.N }()
	var reader io.Reader = wire
	switch strings.ToLower(strings.Join(response.Header.Values("Content-Encoding"), ",")) {
	case "", "identity":
	case "gzip":
		if contentType != "text/html" {
			stats.reason = "encoding"
			return nil, nil, ErrUnavailable
		}
		decoded, err := gzip.NewReader(wire)
		if err != nil {
			stats.reason = bodyFailure(err, wire.N == 0)
			return nil, nil, ErrUnavailable
		}
		defer decoded.Close()
		reader = decoded
	default:
		stats.reason = "encoding"
		return nil, nil, ErrUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || wire.N == 0 || int64(len(body)) > limit {
		stats.reason = bodyFailure(err, wire.N == 0 || int64(len(body)) > limit)
		return nil, nil, ErrUnavailable
	}
	if strings.HasPrefix(contentType, "image/") && http.DetectContentType(body) != contentType {
		stats.reason = "type"
		return nil, nil, ErrUnavailable
	}
	stats.outcome = "read"
	return body, response.Request.URL, nil
}

func bodyFailure(err error, oversized bool) string {
	if oversized {
		return "size"
	}
	if reason := requestFailure(err, false); reason != "transport" {
		return reason
	}
	return "read"
}

func (fetcher *Fetcher) normalize(target *url.URL) error {
	if target == nil || len(target.String()) > maxURL || target.Opaque != "" || target.User != nil {
		return ErrDestination
	}
	port := target.Port()
	if !(target.Scheme == "http" && (port == "" || port == "80") || target.Scheme == "https" && (port == "" || port == "443")) {
		return ErrDestination
	}
	host := strings.ToLower(strings.TrimSuffix(target.Hostname(), "."))
	if !validHost(host) {
		return ErrDestination
	}
	for _, denied := range fetcher.denied {
		if host == denied || strings.HasSuffix(host, "."+denied) {
			return ErrDestination
		}
	}
	target.Host, target.RawQuery, target.Fragment, target.RawFragment, target.ForceQuery = host, "", "", "", false
	return nil
}

func validHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
				return false
			}
		}
	}
	for _, char := range host[strings.LastIndexByte(host, '.')+1:] {
		if char >= 'a' && char <= 'z' {
			return true
		}
	}
	return false
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func (fetcher *Fetcher) public(address netip.Addr) bool {
	if !address.IsGlobalUnicast() || address.IsPrivate() || address.Zone() != "" || (address.Is6() && !globalIPv6.Contains(address)) {
		return false
	}
	for _, prefixes := range [][]netip.Prefix{special, fetcher.blocked} {
		for _, prefix := range prefixes {
			if prefix.Contains(address) {
				return false
			}
		}
	}
	return true
}

func (fetcher *Fetcher) dialPublic(ctx context.Context, network, destination string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(destination)
	if err != nil || (port != "80" && port != "443") || !validHost(host) {
		return nil, ErrDestination
	}
	addresses, err := fetcher.lookup(ctx, "ip", host+".")
	if err != nil || len(addresses) == 0 {
		return nil, errors.Join(errDial, err)
	}
	for _, address := range addresses {
		if !fetcher.allowAddress(address.Unmap()) {
			return nil, ErrDestination
		}
	}
	connection, err := fetcher.dial(ctx, network, net.JoinHostPort(addresses[0].Unmap().String(), port))
	if err != nil {
		return nil, errors.Join(errDial, err)
	}
	return connection, nil
}
