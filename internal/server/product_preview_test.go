package server

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/frecklelabs/underwraps/internal/data"
)

const previewFixtureEndpoint = "http://preview.fixture.svc.example.invalid/preview"

type previewTransport func(*http.Request) (*http.Response, error)

func (transport previewTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func previewFixtureToken() string {
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("f", 32)))
}

func TestProductPreviewConfig(t *testing.T) {
	for _, config := range [][2]string{{}, {"", previewFixtureToken()}, {previewFixtureEndpoint, ""}} {
		client, err := newPreviewClient(config[0], config[1])
		if err != nil || client != nil {
			t.Fatal("partial configuration did not disable preview")
		}
	}
	for _, endpoint := range []string{
		"http://example.invalid/preview", "https://preview.fixture.svc.example.invalid/preview",
		previewFixtureEndpoint + "?", strings.Replace(previewFixtureEndpoint, "/preview", ":81/preview", 1),
		strings.Replace(previewFixtureEndpoint, "preview.fixture", "user@preview.fixture", 1),
	} {
		if _, err := newPreviewClient(endpoint, previewFixtureToken()); err == nil {
			t.Fatalf("allowed invalid endpoint %s", endpoint)
		}
	}
	if _, err := newPreviewClient(previewFixtureEndpoint, "bad-format"); err == nil {
		t.Fatal("allowed invalid credential")
	}
}

func TestProductPreviewBrowserBoundary(t *testing.T) {
	fixture := newFixture(t)
	ownerCookie, ownerCSRF := fixture.login(t, "owner")
	managerCookie, managerCSRF := fixture.login(t, "second")
	ctx := context.Background()
	date := time.Now().AddDate(0, 0, 2).Format("2006-01-02")
	list, err := fixture.store.CreateList(ctx, fixture.owner.Identity, "Fixture", date)
	if err != nil {
		t.Fatal(err)
	}
	other, err := fixture.store.CreateList(ctx, fixture.second.Identity, "Other fixture", date)
	if err != nil {
		t.Fatal(err)
	}
	input := previewInput{List: strconv.FormatInt(list.ID, 10), URL: "https://shop.example.invalid/item?private=value#private"}
	fixture.http(t, ownerCookie, ownerCSRF, "product_preview", input, http.StatusNotFound)
	client, err := newPreviewClient(previewFixtureEndpoint, previewFixtureToken())
	if err != nil {
		t.Fatal(err)
	}
	fixture.s.preview = client
	calls := 0
	client.client.Transport = previewTransport(func(request *http.Request) (*http.Response, error) {
		calls++
		body, _ := io.ReadAll(request.Body)
		if request.Method != "POST" || request.URL.String() != previewFixtureEndpoint ||
			request.Header.Get("Authorization") != "Bearer "+previewFixtureToken() || request.Header.Get("Cookie") != "" ||
			request.Header.Get("X-CSRF-Token") != "" || request.Header.Get("Origin") != "" || string(body) != `{"url":"https://shop.example.invalid/item"}` {
			t.Fatal("unexpected preview request metadata")
		}
		if calls == 1 {
			return previewReply(http.StatusBadGateway, `{}`), nil
		}
		if calls == 2 {
			return previewReply(http.StatusOK, `{}`), nil
		}
		return previewReply(http.StatusOK, `{"name":"Floor lamp","price":"19.99","currency":"USD","jpeg":"fixture-image"}`), nil
	})
	fixture.http(t, nil, "", "product_preview", input, http.StatusUnauthorized)
	fixture.http(t, ownerCookie, "wrong", "product_preview", input, http.StatusForbidden)
	fixture.http(t, managerCookie, managerCSRF, "product_preview", input, http.StatusNotFound)
	fixture.http(t, ownerCookie, ownerCSRF, "product_preview", previewInput{List: strconv.FormatInt(other.ID, 10), URL: input.URL}, http.StatusNotFound)
	fixture.http(t, ownerCookie, ownerCSRF, "product_preview", previewInput{List: input.List, URL: "https://user@shop.example.invalid/"}, http.StatusBadRequest)
	if calls != 0 {
		t.Fatal("unauthorized or invalid request reached the preview service")
	}
	fixture.http(t, ownerCookie, ownerCSRF, "product_preview", input, http.StatusBadGateway)
	fixture.http(t, ownerCookie, ownerCSRF, "product_preview", input, http.StatusOK)
	for range previewBurst {
		result := fixture.http(t, ownerCookie, ownerCSRF, "product_preview", input, http.StatusOK)
		if string(result) != `{"name":"Floor lamp","price":"USD 19.99"}` {
			t.Fatal("browser got unexpected fields")
		}
	}
	fixture.http(t, ownerCookie, ownerCSRF, "product_preview", input, http.StatusTooManyRequests)
	view, err := fixture.store.ListDetail(ctx, fixture.owner.Identity, list.ID, data.Page{Limit: 10})
	if err != nil || view.Owner == nil || view.Owner.Count != 0 {
		t.Fatal("preview changed the list")
	}
	fixture.advance.Store(true)
	fixture.http(t, ownerCookie, ownerCSRF, "product_preview", input, http.StatusConflict)
	if calls != previewBurst+2 {
		t.Fatal("rejected attempt contacted the preview service")
	}
}

func TestPreviewAllowanceReservationAndRefill(t *testing.T) {
	client := &previewClient{budgets: make(map[int64]*previewBudget)}
	now := time.Unix(0, 0)
	for range previewBurst - 1 {
		budget := client.admit(1, now)
		if budget == nil {
			t.Fatal("burst exhausted too soon")
		}
		client.finishPreview(1, budget, now, true)
	}
	budget := client.admit(1, now)
	if budget == nil || client.admit(1, now) != nil || client.admit(2, now) == nil {
		t.Fatal("in-flight reservation was not per account")
	}
	client.finishPreview(1, budget, now, false)
	budget = client.admit(1, now)
	if budget == nil {
		t.Fatal("failed preview did not release reservation")
	}
	client.finishPreview(1, budget, now, true)
	if client.admit(1, now.Add(previewRefill-time.Nanosecond)) != nil || client.admit(1, now.Add(previewRefill)) == nil {
		t.Fatal("allowance did not refill after one interval")
	}
}

func previewReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

func TestProductPreviewResponse(t *testing.T) {
	for _, fixture := range []struct {
		name   string
		status int
		body   string
		want   previewFields
		ok     bool
	}{
		{"name only", 200, `{"name":"  Lamp  "}`, previewFields{Name: "Lamp"}, true},
		{"unusable text", 200, `{"name":"<img>","price":"12","currency":"usd"}`, previewFields{}, true},
		{"empty object", 200, `{}`, previewFields{}, true},
		{"no body", 200, ``, previewFields{}, false},
		{"malformed", 200, `{"name":NaN}`, previewFields{}, false},
		{"unknown fields", 200, `{"raw":"private"}`, previewFields{}, false},
		{"too large", 200, `{"jpeg":"` + strings.Repeat("x", previewReplyLimit) + `"}`, previewFields{}, false},
		{"generic unavailable", 502, `{"name":"private upstream detail"}`, previewFields{}, false},
		{"redirect", 307, `{}`, previewFields{}, false},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			client, err := newPreviewClient(previewFixtureEndpoint, previewFixtureToken())
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			client.client.Transport = previewTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				response := previewReply(fixture.status, fixture.body)
				response.Header.Set("Location", "http://other.example.invalid/")
				return response, nil
			})
			got, image, ok := client.fetch(context.Background(), "https://shop.example.invalid/item")
			if got != fixture.want || len(image) != 0 || ok != fixture.ok || calls != 1 {
				t.Fatal("unexpected result or outbound call count")
			}
		})
	}
}
