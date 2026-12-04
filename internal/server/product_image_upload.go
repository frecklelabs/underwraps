package server

import (
	"errors"
	"io"
	"net/http"

	"github.com/frecklelabs/underwraps/internal/data"
	"github.com/frecklelabs/underwraps/internal/imagecopy"
)

const productUploadLimit = 1 << 20

func (s *Server) uploadProductImage(w http.ResponseWriter, r *http.Request, identity data.Identity, user, list int64) {
	if s.preview == nil || list == 0 {
		send(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err := s.store.RequireActiveListOwner(r.Context(), identity, list); err != nil {
		status, message := publicError(err)
		send(w, status, map[string]string{"error": message})
		return
	}
	select {
	case s.preview.slots <- struct{}{}:
		defer func() { <-s.preview.slots }()
	default:
		send(w, http.StatusServiceUnavailable, map[string]string{"error": "Image processing is busy. Try again shortly."})
		return
	}
	budget := s.preview.admit(user, s.clock())
	if budget == nil {
		send(w, http.StatusTooManyRequests, map[string]string{"error": "Too many image or link attempts. Try again shortly."})
		return
	}
	defer func() { s.preview.finishPreview(user, budget, s.clock(), true) }()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, productUploadLimit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		send(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "Choose a JPEG or PNG up to 1 MiB."})
		return
	}
	if err != nil {
		send(w, http.StatusBadRequest, map[string]string{"error": "Could not read the image."})
		return
	}
	clean := imagecopy.JPEG(r.Context(), body)
	if len(clean) == 0 {
		send(w, http.StatusBadRequest, map[string]string{"error": "Could not process this JPEG or PNG. Try a smaller image."})
		return
	}
	token := s.preview.keepImage(user, list, "", clean, s.clock())
	if token == "" {
		send(w, http.StatusServiceUnavailable, map[string]string{"error": "Image processing is busy. Try again shortly."})
		return
	}
	send(w, http.StatusOK, previewFields{ImageToken: token, ImagePreview: draftImageKey(token)})
}
