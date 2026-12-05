package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/frecklelabs/underwraps/internal/data"
)

func productImageFixture(t *testing.T, width int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, width, 4)), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProductJPEGValidation(t *testing.T) {
	encode := func(value []byte) json.RawMessage {
		raw, _ := json.Marshal(value)
		return raw
	}
	valid := productImageFixture(t, 4)
	withTrailer := append(bytes.Clone(valid), []byte("untrusted trailer")...)
	clean := validatedProductJPEG(encode(withTrailer))
	if len(clean) == 0 || bytes.Contains(clean, []byte("untrusted trailer")) {
		t.Fatal("image was not re-encoded")
	}
	for _, raw := range []json.RawMessage{nil, []byte(`"???"`), encode([]byte("<svg>")), encode(valid[:len(valid)/2]), encode(productImageFixture(t, 513)), encode(make([]byte, 128<<10+1))} {
		if len(validatedProductJPEG(raw)) != 0 {
			t.Fatal("invalid image accepted")
		}
	}
}

func TestProductImageUpload(t *testing.T) {
	fixture := newFixture(t)
	owner, csrf := fixture.login(t, "owner")
	viewer, viewerCSRF := fixture.login(t, "second")
	ctx := context.Background()
	list, err := fixture.store.CreateList(ctx, fixture.owner.Identity, "Upload fixture", time.Now().AddDate(0, 0, 2).Format("2006-01-02"))
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.PrepareProductImages(ctx); err != nil {
		t.Fatal(err)
	}
	listID := strconv.FormatInt(list.ID, 10)
	client, err := newPreviewClient(previewFixtureEndpoint, previewFixtureToken())
	if err != nil {
		t.Fatal(err)
	}
	client.client.Transport = previewTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("upload must not use the fetcher")
		return nil, nil
	})
	fixture.s.preview = client
	upload := func(cookie *http.Cookie, token string, body []byte, want int) []byte {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/product_image_upload/"+listID, bytes.NewReader(body))
		request.Header.Set("Origin", fixture.s.cfg.Origin)
		request.Header.Set("Content-Type", "application/octet-stream")
		request.Header.Set("X-CSRF-Token", token)
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		fixture.handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("upload returned %d, want %d: %s", response.Code, want, response.Body)
		}
		return response.Body.Bytes()
	}
	var input bytes.Buffer
	if err := png.Encode(&input, image.NewNRGBA(image.Rect(0, 0, 768, 384))); err != nil {
		t.Fatal(err)
	}
	upload(viewer, viewerCSRF, input.Bytes(), 404)
	upload(owner, "wrong", input.Bytes(), 403)
	upload(owner, csrf, make([]byte, productUploadLimit+1), 413)
	upload(owner, csrf, []byte("<svg>"), 400)
	var result previewFields
	if err := json.Unmarshal(upload(owner, csrf, input.Bytes(), 200), &result); err != nil || result.ImageToken == "" || result.ImagePreview == "" || result.ImageToken == result.ImagePreview {
		t.Fatalf("missing or unsafe draft keys: %v", err)
	}
	clean := client.draftImage(result.ImagePreview, list.ID, fixture.s.clock())
	config, err := jpeg.DecodeConfig(bytes.NewReader(clean))
	if err != nil || config.Width != 512 || config.Height != 256 {
		t.Fatalf("invalid resized JPEG: %v, %v", config, err)
	}
	add := map[string]any{"list": listID, "request": data.Request{Name: "Uploaded", Quantity: 1}, "image_token": result.ImageToken}
	fixture.http(t, owner, csrf, "add_request", add, 200)
	fixture.http(t, owner, csrf, "add_request", add, 409)
}

func TestProductImageBrowserLifecycle(t *testing.T) {
	fixture := newFixture(t)
	owner, csrf := fixture.login(t, "owner")
	viewer, viewerCSRF := fixture.login(t, "second")
	ctx := context.Background()
	list, err := fixture.store.CreateList(ctx, fixture.owner.Identity, "Image fixture", time.Now().AddDate(0, 0, 2).Format("2006-01-02"))
	if err != nil {
		t.Fatal(err)
	}
	listID := strconv.FormatInt(list.ID, 10)
	if err := fixture.store.PrepareProductImages(ctx); err != nil {
		t.Fatal(err)
	}
	client, err := newPreviewClient(previewFixtureEndpoint, previewFixtureToken())
	if err != nil {
		t.Fatal(err)
	}
	fixture.s.preview = client
	response, _ := json.Marshal(map[string]any{"jpeg": productImageFixture(t, 4)})
	calls := 0
	client.client.Transport = previewTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return previewReply(http.StatusOK, string(response)), nil
	})
	const productURL = "https://shop.example.invalid/item"
	const storedURL = productURL + "?variant=blue%20dark&variant=red&cp=custom#details"
	const pastedURL = productURL + "?variant=blue%20dark&%75tm_source=ad&gClid=ad&variant=red&cp=custom#details"
	var preview previewFields
	if err := json.Unmarshal(fixture.http(t, owner, csrf, "product_preview", previewInput{List: listID, URL: pastedURL}, 200), &preview); err != nil || preview.ImageToken == "" {
		t.Fatal("image preview missing")
	}
	if preview.Link != storedURL {
		t.Fatal("draft link did not remove tracking while preserving functional parameters and fragment")
	}
	draftPath := "/product-images/" + listID + "/draft-" + preview.ImagePreview
	if preview.ImagePreview == "" || preview.ImagePreview == preview.ImageToken {
		t.Fatal("draft image key is missing or exposes the save token")
	}
	get := func(cookie *http.Cookie, path, site string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		fixture.handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("image GET returned %d, want %d", w.Code, status)
		}
		return w
	}
	get(nil, draftPath, "same-origin", 404)
	get(viewer, draftPath, "same-origin", 404)
	get(owner, draftPath, "cross-site", 404)
	draft := get(owner, draftPath, "same-origin", 200)
	if draft.Header().Get("Cache-Control") != "no-store" || draft.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatal("unsafe draft image headers")
	}
	if _, err := jpeg.Decode(draft.Body); err != nil {
		t.Fatal("draft response is not JPEG")
	}
	request := data.Request{Name: "Gift", Link: pastedURL, Quantity: 1}
	args := map[string]any{"list": listID, "request": request, "image_token": preview.ImageToken}
	fixture.http(t, viewer, viewerCSRF, "add_request", args, 404)
	fixture.http(t, owner, "wrong", "add_request", args, 403)
	wrongLink := request
	wrongLink.Link = productURL + "/different"
	args["request"] = wrongLink
	fixture.http(t, owner, csrf, "add_request", args, 409)
	get(owner, draftPath, "same-origin", 200)
	request.Link = preview.Link
	args["request"] = request
	var item struct{ ID string }
	if err := json.Unmarshal(fixture.http(t, owner, csrf, "add_request", args, 200), &item); err != nil || item.ID == "" {
		t.Fatal("save failed")
	}
	fixture.http(t, owner, csrf, "add_request", args, 409)
	get(owner, draftPath, "same-origin", 404)
	if calls != 1 {
		t.Fatal("save or replay called the fetcher")
	}
	path := "/product-images/" + listID + "/" + item.ID
	get(nil, path, "same-origin", 404)
	get(owner, path, "cross-site", 404)
	w := get(viewer, path, "same-origin", 200)
	if w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("unsafe image headers")
	}
	if _, err := jpeg.Decode(w.Body); err != nil {
		t.Fatal("stored response is not JPEG")
	}
	detail := fixture.http(t, viewer, viewerCSRF, "detail", map[string]string{"list": listID}, 200)
	if !bytes.Contains(detail, []byte(`"product_images":{"`+item.ID+`":true}`)) {
		t.Fatal("browser projection missing visible image")
	}
	encodedLink, _ := json.Marshal(storedURL)
	if !bytes.Contains(detail, encodedLink) {
		t.Fatal("stored browser link did not preserve functional parameters")
	}
	fixture.http(t, owner, csrf, "set_sharing", map[string]any{"list": listID, "access": []any{}}, 200)
	get(viewer, path, "same-origin", 404)
	get(owner, "/product-images/999/"+item.ID, "same-origin", 404)
	fixture.http(t, owner, csrf, "delete_request", map[string]string{"list": listID, "item": item.ID}, 200)
	get(owner, path, "same-origin", 404)
	fixture.http(t, owner, csrf, "restore_request", map[string]string{"list": listID, "item": item.ID}, 200)
	get(owner, path, "same-origin", 200)
	fixture.http(t, owner, csrf, "update_request", map[string]any{"list": listID, "item": item.ID, "request": wrongLink}, 200)
	get(owner, path, "same-origin", 404)
}

func TestCleanProductLink(t *testing.T) {
	const base = "https://shop.example.invalid/item"
	for raw, want := range map[string]string{
		base + "?UTM_SOURCE=ad&gad_source=6&fbclid=ad#details": base + "#details",
		base + "?variant=x%2Fy&cp=custom&variant=red#details":  base + "?variant=x%2Fy&cp=custom&variant=red#details",
		base + "?variant=x+y&%fg=1&ttclid=ad&style=7":          base + "?variant=x+y&%fg=1&style=7",
	} {
		if got := cleanProductLink(raw); got != want {
			t.Errorf("cleanProductLink(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestPendingProductImageBounds(t *testing.T) {
	client, err := newPreviewClient(previewFixtureEndpoint, previewFixtureToken())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	const link = "https://shop.example.invalid/item"
	for list := int64(1); list <= 16; list++ {
		if client.keepImage(1, list, link, []byte{1}, now) == "" {
			t.Fatal("pending slots filled early")
		}
	}
	if client.keepImage(1, 17, link, []byte{1}, now) != "" {
		t.Fatal("pending image bound exceeded")
	}
	later := now.Add(10 * time.Minute)
	token := client.keepImage(1, 17, link, []byte{1}, later)
	if token == "" || len(client.takeImage(token, 2, 17, link, later)) != 0 || len(client.takeImage(token, 1, 18, link, later)) != 0 || len(client.takeImage(token, 1, 17, link, later.Add(10*time.Minute))) != 0 {
		t.Fatal("pending image binding or expiry failed")
	}
}
