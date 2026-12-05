package handler

import (
	"context"
	"errors"
	"go-fhir-phase1/internal"
	"log"
	"net/http"
	"strings"
)

const maxBodySize = 1 << 20 // 1 MiB

func sendError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, internal.ErrInvalid):
		internal.WriteOutcome(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, internal.ErrNotFound):
		internal.WriteOutcome(w, http.StatusNotFound, "not-found", "resource not found")
	case errors.Is(err, internal.ErrGone):
		internal.WriteOutcome(w, http.StatusGone, "deleted", "resource deleted; previous versions are available through history")
	case errors.Is(err, internal.ErrConflict):
		internal.WriteOutcome(w, http.StatusConflict, "conflict", "resource conflict")
	case errors.Is(err, internal.ErrPrecondition):
		internal.WriteOutcome(w, http.StatusPreconditionFailed, "conflict", "resource version has changed; read it again before updating")
	case errors.Is(err, internal.ErrUnsupportedMedia):
		internal.WriteOutcome(w, http.StatusUnsupportedMediaType, "not-supported", err.Error())
	case errors.As(err, &tooLarge):
		internal.WriteOutcome(w, http.StatusRequestEntityTooLarge, "too-long", "request body exceeds 1 MiB")
	case errors.Is(err, context.DeadlineExceeded):
		internal.WriteOutcome(w, http.StatusGatewayTimeout, "timeout", "request timed out")
	case errors.Is(err, context.Canceled):
		internal.WriteOutcome(w, http.StatusRequestTimeout, "timeout", "request canceled")
	default:
		log.Printf("request failed: %v", err)
		internal.WriteOutcome(w, http.StatusInternalServerError, "exception", "internal server error")
	}
}

func requestID(r *http.Request, resourceType string) (string, error) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/"+resourceType)
	id := ""
	if path != "" {
		id = strings.TrimPrefix(path, "/")
		if !internal.ValidID(id) {
			return "", internal.Invalid("invalid resource path")
		}
	}
	queryID := r.URL.Query().Get("id")
	if id != "" && queryID != "" && id != queryID {
		return "", internal.Invalid("path and query ids disagree")
	}
	if id == "" {
		id = queryID
	}
	if id != "" && !internal.ValidID(id) {
		return "", internal.Invalid("invalid resource id")
	}
	return id, nil
}

func ifMatch(r *http.Request) (string, error) {
	value := r.Header.Get("If-Match")
	if value == "" {
		return "", nil
	}
	if !strings.HasPrefix(value, "W/\"") || !strings.HasSuffix(value, "\"") {
		return "", internal.Invalid("If-Match must be a single weak ETag, for example W/\"1\"")
	}
	version := strings.TrimSuffix(strings.TrimPrefix(value, "W/\""), "\"")
	if !internal.ValidID(version) {
		return "", internal.Invalid("invalid If-Match version")
	}
	return version, nil
}

func resourceURL(r *http.Request, resourceType, id string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/api/v1/" + resourceType + "/" + id
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	internal.WriteOutcome(w, http.StatusMethodNotAllowed, "not-supported", "method not allowed for this resource path")
}
