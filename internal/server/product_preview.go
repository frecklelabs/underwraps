package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/jpeg"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/frecklelabs/underwraps/internal/data"
)

const (
	previewReplyLimit = 192 << 10
	previewRefill     = time.Minute
	previewBurst      = 10
	previewCapacity   = previewBurst * previewRefill
	previewUserLimit  = 4096
)

var (
	previewService  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.){2}svc\.([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	previewPrice    = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,4})?$`)
	previewCurrency = regexp.MustCompile(`^[A-Z]{3}$`)
)

type previewClient struct {
	endpoint string
	token    string
	client   *http.Client
	slots    chan struct{}
	mu       sync.Mutex
	budgets  map[int64]*previewBudget
	images   map[string]pendingProductImage
}

type previewBudget struct {
	credit  time.Duration
	updated time.Time
	pending int
}

func (budget *previewBudget) refill(now time.Time) {
	if now.After(budget.updated) {
		budget.credit += min(now.Sub(budget.updated), previewCapacity-budget.credit)
		budget.updated = now
	}
}

type previewInput struct {
	List string `json:"list"`
	URL  string `json:"url"`
}

type previewFields struct {
	Name         string `json:"name,omitempty"`
	Price        string `json:"price,omitempty"`
	ImageToken   string `json:"image_token,omitempty"`
	ImagePreview string `json:"image_preview,omitempty"`
	Link         string `json:"link,omitempty"`
}

func newPreviewClient(rawEndpoint, token string) (*previewClient, error) {
	if rawEndpoint == "" || token == "" {
		return nil, nil
	}
	endpoint, err := url.Parse(rawEndpoint)
	if err != nil || endpoint.Scheme != "http" || len(endpoint.Host) > 253 || !previewService.MatchString(endpoint.Host) || rawEndpoint != "http://"+endpoint.Host+"/preview" {
		return nil, errors.New("invalid preview service endpoint")
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(decoded) != 32 || base64.RawURLEncoding.EncodeToString(decoded) != token {
		return nil, errors.New("invalid preview caller credential")
	}
	return &previewClient{
		endpoint: rawEndpoint,
		token:    token,
		client: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				DialContext:            (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
				DisableCompression:     true,
				MaxResponseHeaderBytes: 8 << 10,
				MaxConnsPerHost:        2,
				IdleConnTimeout:        30 * time.Second,
			},
		},
		slots:   make(chan struct{}, 2),
		budgets: make(map[int64]*previewBudget),
		images:  make(map[string]pendingProductImage),
	}, nil
}

func normalizePreviewLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 2048 || !safeURL(raw) {
		return ""
	}
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" || net.ParseIP(target.Hostname()) != nil {
		return ""
	}
	if port := target.Port(); port != "" && !(port == "443" && target.Scheme == "https" || port == "80" && target.Scheme == "http") {
		return ""
	}
	target.RawQuery, target.Fragment, target.RawFragment, target.ForceQuery = "", "", "", false
	return target.String()
}

func (client *previewClient) admit(user int64, now time.Time) *previewBudget {
	client.mu.Lock()
	defer client.mu.Unlock()
	budget := client.budgets[user]
	if budget == nil {
		if len(client.budgets) >= previewUserLimit {
			for key, entry := range client.budgets {
				entry.refill(now)
				if entry.pending == 0 && entry.credit == previewCapacity {
					delete(client.budgets, key)
				}
			}
			if len(client.budgets) >= previewUserLimit {
				return nil
			}
		}
		budget = &previewBudget{credit: previewCapacity, updated: now}
		client.budgets[user] = budget
	}
	budget.refill(now)
	if budget.credit < time.Duration(budget.pending+1)*previewRefill {
		return nil
	}
	budget.pending++
	return budget
}

func (client *previewClient) finishPreview(user int64, budget *previewBudget, now time.Time, success bool) {
	client.mu.Lock()
	defer client.mu.Unlock()
	budget.refill(now)
	budget.pending--
	if success {
		budget.credit -= previewRefill
	}
	if budget.pending == 0 && budget.credit == previewCapacity {
		delete(client.budgets, user)
	}
}

func (client *previewClient) fetch(ctx context.Context, resourceURL string, imageOnly bool) (previewFields, []byte, bool) {
	body, _ := json.Marshal(struct {
		URL string `json:"url"`
	}{resourceURL})
	endpoint := client.endpoint
	if imageOnly {
		endpoint += "/image"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return previewFields{}, nil, false
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+client.token)
	response, err := client.client.Do(request)
	if err != nil {
		return previewFields{}, nil, false
	}
	defer response.Body.Close()
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || response.StatusCode != http.StatusOK || response.ContentLength > previewReplyLimit {
		return previewFields{}, nil, false
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, previewReplyLimit+1))
	if err != nil || len(payload) > previewReplyLimit {
		return previewFields{}, nil, false
	}
	var reply *struct {
		Name     string          `json:"name"`
		Price    string          `json:"price"`
		Currency string          `json:"currency"`
		JPEG     json.RawMessage `json:"jpeg"`
	}
	if len(bytes.TrimSpace(payload)) == 0 || decode(payload, &reply) != nil || reply == nil {
		return previewFields{}, nil, false
	}
	var fields previewFields
	name := strings.TrimSpace(reply.Name)
	if len(name) <= 300 && !strings.ContainsAny(name, "<>") && !strings.ContainsFunc(name, func(char rune) bool {
		return unicode.IsControl(char) || unicode.Is(unicode.Cf, char)
	}) {
		fields.Name = name
	}
	if previewPrice.MatchString(reply.Price) && previewCurrency.MatchString(reply.Currency) {
		fields.Price = reply.Currency + " " + reply.Price
	}
	return fields, validatedProductJPEG(reply.JPEG), true
}

func validatedProductJPEG(raw json.RawMessage) []byte {
	var incoming []byte
	if json.Unmarshal(raw, &incoming) != nil || len(incoming) == 0 || len(incoming) > 128<<10 {
		return nil
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(incoming))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 512 || config.Height > 512 {
		return nil
	}
	pixels, err := jpeg.Decode(bytes.NewReader(incoming))
	if err != nil {
		return nil
	}
	var clean bytes.Buffer
	if jpeg.Encode(&clean, pixels, &jpeg.Options{Quality: 75}) != nil || clean.Len() > 128<<10 {
		return nil
	}
	return clean.Bytes()
}

func (s *Server) productPreview(w http.ResponseWriter, r *http.Request, identity data.Identity, user int64, raw []byte, imageOnly bool) {
	if s.preview == nil {
		send(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	var input previewInput
	if decode(raw, &input) != nil || id(input.List) == 0 {
		send(w, http.StatusBadRequest, map[string]string{"error": "invalid input"})
		return
	}
	if err := s.store.RequireActiveListOwner(r.Context(), identity, id(input.List)); err != nil {
		status, message := publicError(err)
		send(w, status, map[string]string{"error": message})
		return
	}
	productURL := normalizePreviewLink(input.URL)
	if productURL == "" {
		if imageOnly {
			send(w, http.StatusBadRequest, map[string]string{"error": "Enter a public JPEG or PNG image link."})
			return
		}
		send(w, http.StatusBadRequest, map[string]string{"error": "Enter a public product link, or fill in the details manually."})
		return
	}
	select {
	case s.preview.slots <- struct{}{}:
		defer func() { <-s.preview.slots }()
	default:
		send(w, http.StatusServiceUnavailable, map[string]string{"error": "Link preview is busy. You can still fill in the details manually."})
		return
	}
	budget := s.preview.admit(user, s.clock())
	if budget == nil {
		send(w, http.StatusTooManyRequests, map[string]string{"error": "Too many link previews. Try again shortly, or fill in the details manually."})
		return
	}
	success := false
	defer func() { s.preview.finishPreview(user, budget, s.clock(), success || imageOnly) }()
	fields, jpeg, ok := s.preview.fetch(r.Context(), productURL, imageOnly)
	imageLink := productURL
	if imageOnly {
		fields = previewFields{}
		imageLink = ""
		if !ok || len(jpeg) == 0 {
			send(w, http.StatusBadGateway, map[string]string{"error": "Could not copy this image. Try another link or upload a JPEG or PNG."})
			return
		}
	}
	if !ok {
		send(w, http.StatusBadGateway, map[string]string{"error": "Could not preview this link. Some shops block automatic lookups. You can still fill in the details manually."})
		return
	}
	if len(jpeg) != 0 {
		fields.ImageToken = s.preview.keepImage(user, id(input.List), imageLink, jpeg, s.clock())
		if fields.ImageToken != "" {
			fields.ImagePreview = draftImageKey(fields.ImageToken)
		}
	}
	if imageOnly && fields.ImageToken == "" {
		send(w, http.StatusServiceUnavailable, map[string]string{"error": "Image processing is busy. Try again shortly."})
		return
	}
	success = fields != (previewFields{})
	if !imageOnly {
		fields.Link = cleanProductLink(strings.TrimSpace(input.URL))
	}
	send(w, http.StatusOK, fields)
}
