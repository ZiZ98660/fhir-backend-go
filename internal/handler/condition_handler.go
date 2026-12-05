package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go-fhir-phase1/internal"
	"go-fhir-phase1/internal/service"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

type ConditionHandler struct{ service *service.ConditionService }

func NewConditionHandler(s *service.ConditionService) *ConditionHandler {
	return &ConditionHandler{service: s}
}

func (h *ConditionHandler) HandleCondition(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/Condition/"), "/")
	if len(parts) >= 2 && parts[1] == "_history" {
		h.handleConditionHistory(w, r, parts)
		return
	}

	id, err := requestID(r, "Condition")
	if err != nil {
		sendError(w, err)
		return
	}

	switch r.Method {
	case http.MethodGet:
		if id != "" {
			c, err := h.service.GetConditionByID(r.Context(), id)
			if err != nil {
				sendError(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/fhir+json")
			if c.Meta.VersionID != "" {
				w.Header().Set("ETag", "W/\""+c.Meta.VersionID+"\"")
			}
			if updatedAt, err := time.Parse(time.RFC3339Nano, c.Meta.LastUpdated); err == nil {
				w.Header().Set("Last-Modified", updatedAt.UTC().Format(http.TimeFormat))
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(c)
			return
		}

		bundle, err := h.service.GetConditionsForPatient(r.Context(), r.URL.Query().Get("patient"))
		if err != nil {
			sendError(w, err)
			return
		}
		for i := range bundle.Entry {
			if value, ok := bundle.Entry[i].Resource.(internal.Condition); ok {
				bundle.Entry[i].FullUrl = resourceURL(r, "Condition", value.ID)
			}
		}
		w.Header().Set("Content-Type", "application/fhir+json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(bundle)

	case http.MethodPost:
		if id != "" {
			methodNotAllowed(w, "GET, PUT, PATCH, DELETE")
			return
		}
		media, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaErr != nil || (media != "application/fhir+json" && media != "application/json") {
			sendError(w, fmt.Errorf("%w: expected application/fhir+json or application/json", internal.ErrUnsupportedMedia))
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodySize))
		if err != nil {
			sendError(w, err)
			return
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var c *internal.Condition
		if err := decoder.Decode(&c); err != nil {
			sendError(w, internal.Invalid("invalid or unsupported JSON: %v", err))
			return
		}
		if c == nil {
			sendError(w, internal.Invalid("a resource object is required"))
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			sendError(w, internal.Invalid("exactly one JSON resource is required"))
			return
		}

		created, err := h.service.CreateCondition(r.Context(), *c)
		if err != nil {
			sendError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/fhir+json")
		if created.Meta.VersionID != "" {
			w.Header().Set("ETag", "W/\""+created.Meta.VersionID+"\"")
		}
		if updatedAt, err := time.Parse(time.RFC3339Nano, created.Meta.LastUpdated); err == nil {
			w.Header().Set("Last-Modified", updatedAt.UTC().Format(http.TimeFormat))
		}
		w.Header().Set("Location", resourceURL(r, "Condition", created.ID))
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(created)

	case http.MethodPut, http.MethodPatch:
		if id == "" {
			sendError(w, internal.Invalid("resource id is required"))
			return
		}
		version, err := ifMatch(r)
		if err != nil {
			sendError(w, err)
			return
		}
		var updated internal.Condition
		if r.Method == http.MethodPut {
			media, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if mediaErr != nil || (media != "application/fhir+json" && media != "application/json") {
				sendError(w, fmt.Errorf("%w: expected application/fhir+json or application/json", internal.ErrUnsupportedMedia))
				return
			}
			data, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodySize))
			if readErr != nil {
				sendError(w, readErr)
				return
			}
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.DisallowUnknownFields()
			var resource *internal.Condition
			if err := decoder.Decode(&resource); err != nil {
				sendError(w, internal.Invalid("invalid or unsupported JSON: %v", err))
				return
			}
			if resource == nil {
				sendError(w, internal.Invalid("a resource object is required"))
				return
			}
			if err := decoder.Decode(new(any)); err != io.EOF {
				sendError(w, internal.Invalid("exactly one JSON resource is required"))
				return
			}
			updated, err = h.service.UpdateCondition(r.Context(), id, *resource, version)
		} else {
			media, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if mediaErr != nil || media != "application/json-patch+json" {
				sendError(w, fmt.Errorf("%w: expected application/json-patch+json", internal.ErrUnsupportedMedia))
				return
			}
			data, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodySize))
			if readErr != nil {
				sendError(w, readErr)
				return
			}
			updated, err = h.service.PatchCondition(r.Context(), id, data, version)
		}
		if err != nil {
			sendError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/fhir+json")
		if updated.Meta.VersionID != "" {
			w.Header().Set("ETag", "W/\""+updated.Meta.VersionID+"\"")
		}
		if updatedAt, err := time.Parse(time.RFC3339Nano, updated.Meta.LastUpdated); err == nil {
			w.Header().Set("Last-Modified", updatedAt.UTC().Format(http.TimeFormat))
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(updated)

	case http.MethodDelete:
		version, err := ifMatch(r)
		if err != nil {
			sendError(w, err)
			return
		}
		if err := h.service.DeleteCondition(r.Context(), id, version); err != nil {
			sendError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		methodNotAllowed(w, "GET, POST, PUT, PATCH, DELETE")
	}
}

func (h *ConditionHandler) handleConditionHistory(w http.ResponseWriter, r *http.Request, parts []string) {
	if (len(parts) != 2 && len(parts) != 3) || !internal.ValidID(parts[0]) {
		sendError(w, internal.Invalid("invalid history path"))
		return
	}
	id := parts[0]
	for _, name := range []string{"_count", "_since", "_at", "_list"} {
		if r.URL.Query().Has(name) {
			sendError(w, internal.Invalid("history filters and pagination are not supported yet"))
			return
		}
	}
	if queryID := r.URL.Query().Get("id"); queryID != "" && queryID != id {
		sendError(w, internal.Invalid("path and query ids disagree"))
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	if len(parts) == 3 {
		resource, meta, err := h.service.GetConditionVersion(r.Context(), id, parts[2])
		if err != nil {
			sendError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/fhir+json")
		if meta.VersionID != "" {
			w.Header().Set("ETag", "W/\""+meta.VersionID+"\"")
		}
		if updatedAt, err := time.Parse(time.RFC3339Nano, meta.LastUpdated); err == nil {
			w.Header().Set("Last-Modified", updatedAt.UTC().Format(http.TimeFormat))
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resource)
		return
	}

	bundle, err := h.service.GetConditionHistory(r.Context(), id)
	if err != nil {
		sendError(w, err)
		return
	}
	for i := range bundle.Entry {
		bundle.Entry[i].FullUrl = resourceURL(r, "Condition", id)
	}
	w.Header().Set("Content-Type", "application/fhir+json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(bundle)
}
