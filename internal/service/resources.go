package service

import (
	"encoding/json"
	"fmt"
	"go-fhir-phase1/internal"
	"go-fhir-phase1/internal/repository"
	"time"
)

func resourceHistoryBundle(versions []repository.ResourceVersion, id, kind string) (internal.Bundle, error) {
	total := len(versions)
	bundle := internal.Bundle{ResourceType: "Bundle", Type: "history", Total: &total}
	for _, version := range versions {
		entry := internal.BundleEntry{
			Request:  &internal.BundleRequest{Method: version.Method, URL: kind + "/" + id},
			Response: &internal.BundleResponse{Status: "200", ETag: "W/\"" + version.VersionID + "\"", LastModified: version.RecordedAt.UTC().Format(time.RFC3339Nano)},
		}
		if version.Method == "POST" {
			entry.Request.URL = kind
			entry.Response.Status = "201"
		}
		if version.Method == "DELETE" {
			entry.Response.Status = "204"
		} else {
			resource, meta, err := resourceVersionResource(version, id, kind)
			if err != nil {
				return internal.Bundle{}, err
			}
			entry.Resource = resource
			entry.Response.LastModified = meta.LastUpdated
		}
		bundle.Entry = append(bundle.Entry, entry)
	}
	return bundle, nil
}

func resourceVersionResource(version repository.ResourceVersion, id, resourceType string) (json.RawMessage, internal.Meta, error) {
	var document map[string]json.RawMessage
	if err := json.Unmarshal(version.Data, &document); err != nil {
		return nil, internal.Meta{}, err
	}
	if document == nil {
		return nil, internal.Meta{}, fmt.Errorf("stored resource version is null")
	}
	var header struct {
		ID           string
		ResourceType string
	}
	if err := json.Unmarshal(version.Data, &header); err != nil {
		return nil, internal.Meta{}, err
	}
	if header.ID != id || header.ResourceType != resourceType {
		return nil, internal.Meta{}, fmt.Errorf("stored resource version has invalid identity")
	}
	var metadata map[string]json.RawMessage
	if raw, ok := document["meta"]; ok {
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return nil, internal.Meta{}, err
		}
	}
	if metadata == nil {
		metadata = make(map[string]json.RawMessage)
	}
	meta := internal.Meta{VersionID: version.VersionID}
	if raw, ok := metadata["lastUpdated"]; ok {
		if err := json.Unmarshal(raw, &meta.LastUpdated); err != nil {
			return nil, internal.Meta{}, err
		}
	}
	if meta.LastUpdated == "" {
		meta.LastUpdated = version.RecordedAt.UTC().Format(time.RFC3339Nano)
	}
	metadata["versionId"], _ = json.Marshal(meta.VersionID)
	metadata["lastUpdated"], _ = json.Marshal(meta.LastUpdated)
	document["meta"], _ = json.Marshal(metadata)
	data, err := json.Marshal(document)
	return data, meta, err
}
