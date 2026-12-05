package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"go-fhir-phase1/internal"
	"go-fhir-phase1/internal/repository"
	"io"
	"strconv"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
)

type ObservationService struct{ repo repository.ObservationStore }

func NewObservationService(repo repository.ObservationStore) *ObservationService {
	return &ObservationService{repo: repo}
}

func (s *ObservationService) CreateObservation(ctx context.Context, o internal.Observation) (internal.Observation, error) {
	if err := o.Validate(); err != nil {
		return internal.Observation{}, err
	}
	o.ID = "obs-" + rand.Text()
	o.Meta = internal.Meta{
		VersionID:   "1",
		LastUpdated: time.Now().UTC().Format(time.RFC3339Nano),
	}
	data, err := json.Marshal(o)
	if err != nil {
		return internal.Observation{}, err
	}
	if err := s.repo.SaveObservation(ctx, o, data); err != nil {
		return internal.Observation{}, err
	}
	return o, nil
}

func (s *ObservationService) GetObservationsForPatient(ctx context.Context, patient string) (internal.Bundle, error) {
	id, err := internal.PatientSearchID(patient)
	if err != nil {
		return internal.Bundle{}, err
	}
	documents, err := s.repo.GetObservationsByPatient(ctx, id)
	if err != nil {
		return internal.Bundle{}, err
	}
	total := len(documents)
	bundle := internal.Bundle{ResourceType: "Bundle", Type: "searchset", Total: &total}
	for _, data := range documents {
		o, err := decodeStoredObservation(data, "")
		if err != nil {
			return internal.Bundle{}, err
		}
		bundle.Entry = append(bundle.Entry, internal.BundleEntry{Resource: o})
	}
	return bundle, nil
}

func (s *ObservationService) GetObservationByID(ctx context.Context, id string) (internal.Observation, error) {
	if !internal.ValidID(id) {
		return internal.Observation{}, internal.Invalid("invalid observation id")
	}
	data, err := s.repo.GetObservationByID(ctx, id)
	if err != nil {
		return internal.Observation{}, err
	}
	return decodeStoredObservation(data, id)
}

func decodeStoredObservation(data []byte, expectedID string) (internal.Observation, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var o *internal.Observation
	if err := decoder.Decode(&o); err != nil {
		return internal.Observation{}, fmt.Errorf("decode stored resource: %w", err)
	}
	if o == nil {
		return internal.Observation{}, fmt.Errorf("stored resource is null")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return internal.Observation{}, fmt.Errorf("stored resource contains trailing data")
	}
	if !internal.ValidID(o.ID) || (expectedID != "" && o.ID != expectedID) {
		return internal.Observation{}, fmt.Errorf("stored resource id is missing, invalid, or mismatched")
	}
	if err := o.Validate(); err != nil {
		return internal.Observation{}, fmt.Errorf("invalid stored resource: %v", err)
	}
	return *o, nil
}

func (s *ObservationService) UpdateObservation(ctx context.Context, id string, resource internal.Observation, expectedVersion string) (internal.Observation, error) {
	if !internal.ValidID(id) || resource.ID != id {
		return internal.Observation{}, internal.Invalid("body id must match the resource id")
	}
	current, err := s.GetObservationByID(ctx, id)
	if err != nil {
		return internal.Observation{}, err
	}
	if expectedVersion != "" && expectedVersion != current.Meta.VersionID {
		return internal.Observation{}, internal.ErrPrecondition
	}
	return s.replaceObservation(ctx, current, resource)
}

func (s *ObservationService) replaceObservation(ctx context.Context, current, resource internal.Observation) (internal.Observation, error) {
	if resource.ID != current.ID {
		return internal.Observation{}, internal.Invalid("resource id cannot change")
	}
	if resource.Subject.Reference != current.Subject.Reference {
		return internal.Observation{}, internal.Invalid("subject.reference cannot change on an existing Observation")
	}
	if err := resource.Validate(); err != nil {
		return internal.Observation{}, err
	}
	n := 0
	if current.Meta.VersionID != "" {
		var err error
		n, err = strconv.Atoi(current.Meta.VersionID)
		if err != nil || n < 1 || n == int(^uint(0)>>1) {
			return internal.Observation{}, fmt.Errorf("invalid stored Observation version")
		}
	}
	resource.Meta = internal.Meta{
		VersionID:   strconv.Itoa(n + 1),
		LastUpdated: time.Now().UTC().Format(time.RFC3339Nano),
	}
	data, err := json.Marshal(resource)
	if err != nil {
		return internal.Observation{}, err
	}
	if err := s.repo.UpdateObservation(ctx, resource, data, current.Meta.VersionID); err != nil {
		return internal.Observation{}, err
	}
	return resource, nil
}

func (s *ObservationService) PatchObservation(ctx context.Context, id string, patchData []byte, expectedVersion string) (internal.Observation, error) {
	patch, err := jsonpatch.DecodePatch(patchData)
	if err != nil || bytes.Equal(bytes.TrimSpace(patchData), []byte("null")) {
		return internal.Observation{}, internal.Invalid("invalid JSON Patch document")
	}
	current, err := s.GetObservationByID(ctx, id)
	if err != nil {
		return internal.Observation{}, err
	}
	if expectedVersion != "" && expectedVersion != current.Meta.VersionID {
		return internal.Observation{}, internal.ErrPrecondition
	}
	document, err := json.Marshal(current)
	if err != nil {
		return internal.Observation{}, err
	}
	options := jsonpatch.NewApplyOptions()
	options.SupportNegativeIndices = false
	options.AccumulatedCopySizeLimit = 1 << 20
	patched, err := patch.ApplyWithOptions(document, options)
	if err != nil || len(patched) > 1<<20 {
		return internal.Observation{}, internal.Invalid("patch failed or resource exceeds 1 MiB")
	}
	var resource internal.Observation
	decoder := json.NewDecoder(bytes.NewReader(patched))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&resource); err != nil {
		return internal.Observation{}, internal.Invalid("patch produced an unsupported resource: %v", err)
	}
	return s.replaceObservation(ctx, current, resource)
}

func (s *ObservationService) DeleteObservation(ctx context.Context, id, version string) error {
	if !internal.ValidID(id) {
		return internal.Invalid("invalid resource id")
	}
	return s.repo.DeleteObservation(ctx, id, version)
}

func (s *ObservationService) GetObservationHistory(ctx context.Context, id string) (internal.Bundle, error) {
	if !internal.ValidID(id) {
		return internal.Bundle{}, internal.Invalid("invalid resource id")
	}
	versions, err := s.repo.GetObservationHistory(ctx, id)
	if err != nil {
		return internal.Bundle{}, err
	}
	return resourceHistoryBundle(versions, id, "Observation")
}

func (s *ObservationService) GetObservationVersion(ctx context.Context, id, version string) (json.RawMessage, internal.Meta, error) {
	if !internal.ValidID(id) || !internal.ValidID(version) {
		return nil, internal.Meta{}, internal.Invalid("invalid resource id or version")
	}
	entry, err := s.repo.GetObservationVersion(ctx, id, version)
	if err != nil {
		return nil, internal.Meta{}, err
	}
	if entry.Method == "DELETE" {
		return nil, internal.Meta{}, internal.ErrGone
	}
	return resourceVersionResource(entry, id, "Observation")
}
