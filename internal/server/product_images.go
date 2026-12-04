package server

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/frecklelabs/underwraps/internal/data"
)

type pendingProductImage struct {
	user, list int64
	link       string
	jpeg       []byte
	expires    time.Time
}

func cleanProductLink(raw string) string {
	target, err := url.Parse(raw)
	if err != nil || target.RawQuery == "" {
		return raw
	}
	pairs := strings.Split(target.RawQuery, "&")
	kept := pairs[:0]
	for _, pair := range pairs {
		key, _, _ := strings.Cut(pair, "=")
		decoded, err := url.QueryUnescape(key)
		if err == nil && isProductTracking(strings.ToLower(decoded)) {
			continue
		}
		kept = append(kept, pair)
	}
	if len(kept) == len(pairs) {
		return raw
	}
	target.RawQuery, target.ForceQuery = strings.Join(kept, "&"), false
	return target.String()
}

func isProductTracking(name string) bool {
	switch name {
	case "gclid", "dclid", "gbraid", "wbraid", "fbclid", "msclkid", "ttclid":
		return true
	}
	return strings.HasPrefix(name, "utm_") || strings.HasPrefix(name, "gad_")
}

func (client *previewClient) keepImage(user, list int64, link string, jpeg []byte, now time.Time) string {
	client.mu.Lock()
	defer client.mu.Unlock()
	for token, image := range client.images {
		if !now.Before(image.expires) || (image.user == user && image.list == list) {
			delete(client.images, token)
		}
	}
	if len(client.images) >= 16 {
		return ""
	}
	token := randomToken()
	client.images[token] = pendingProductImage{user, list, link, jpeg, now.Add(10 * time.Minute)}
	return token
}

func (client *previewClient) takeImage(token string, user, list int64, link string, now time.Time) []byte {
	client.mu.Lock()
	defer client.mu.Unlock()
	image, ok := client.images[token]
	if !ok || image.user != user || image.list != list || (image.link != "" && image.link != link) || !now.Before(image.expires) {
		return nil
	}
	delete(client.images, token)
	return image.jpeg
}

func draftImageKey(token string) string {
	digest := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func (client *previewClient) draftImage(key string, list int64, now time.Time) []byte {
	client.mu.Lock()
	defer client.mu.Unlock()
	for token, image := range client.images {
		if image.list == list && now.Before(image.expires) && draftImageKey(token) == key {
			return image.jpeg
		}
	}
	return nil
}

func (s *Server) addBrowserRequest(w http.ResponseWriter, r *http.Request, identity data.Identity, user int64, raw []byte) {
	var input struct {
		arguments
		ImageToken string `json:"image_token"`
	}
	if decode(raw, &input) != nil || !validRequest(input.Request) {
		send(w, http.StatusBadRequest, map[string]string{"error": "invalid input"})
		return
	}
	input.Request.Link = cleanProductLink(input.Request.Link)
	list := id(input.List)
	var item any
	var err error
	if input.ImageToken == "" {
		item, err = s.operate(r.Context(), principal{Identity: identity}, "add_request", input.arguments)
	} else if s.preview == nil || len(input.ImageToken) != 43 || input.Request.Image != "" {
		err = data.ErrInvalid
	} else if err = s.store.RequireActiveListOwner(r.Context(), identity, list); err == nil {
		jpeg := s.preview.takeImage(input.ImageToken, user, list, normalizePreviewLink(input.Request.Link), s.clock())
		if len(jpeg) == 0 {
			send(w, http.StatusConflict, map[string]string{"error": "This product image is no longer available. Remove it to save without the image."})
			return
		}
		item, err = s.store.AddRequestWithImage(r.Context(), identity, list, input.Request, jpeg)
	}
	if err == data.ErrProductImageCapacity {
		send(w, http.StatusConflict, map[string]string{"error": "Product image storage is full. Remove the image to save without it."})
		return
	}
	if err != nil {
		code, message := publicError(err)
		send(w, code, map[string]string{"error": message})
		return
	}
	send(w, http.StatusOK, item)
}

func (s *Server) productImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	session, ok := s.browser(r)
	list, key := id(r.PathValue("list")), r.PathValue("item")
	site := r.Header.Get("Sec-Fetch-Site")
	if s.preview == nil || !ok || list == 0 || (site != "" && site != "same-origin" && site != "none") {
		http.NotFound(w, r)
		return
	}
	var jpeg []byte
	if draft, isDraft := strings.CutPrefix(key, "draft-"); isDraft && len(draft) == 43 {
		if s.store.RequireActiveListOwner(r.Context(), session.Principal.Identity, list) == nil {
			jpeg = s.preview.draftImage(draft, list, s.clock())
		}
	} else if item := id(key); item != 0 {
		jpeg, _ = s.store.ProductImage(r.Context(), session.Principal.Identity, list, item)
	}
	if len(jpeg) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(jpeg)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(jpeg)
	}
}
