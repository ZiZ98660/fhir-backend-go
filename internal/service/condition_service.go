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

type ConditionService struct{ repo repository.ConditionStore }

func NewConditionService(repo repository.ConditionStore) *ConditionService {
	return &ConditionService{repo: repo}
}

func (s *ConditionService) CreateCondition(ctx context.Context, c internal.Condition) (internal.Condition, error) {
	if err := c.Validate(); err != nil {
		return internal.Condition{}, err
	}
	c.ID = "cond-" + rand.Text()
	c.Meta = internal.Meta{
		VersionID:   "1",
		LastUpdated: time.Now().UTC().Format(time.RFC3339Nano),
	}
	data, err := json.Marshal(c)
	if err != nil {
		return internal.Condition{}, err
	}
	if err := s.repo.SaveCondition(ctx, c, data); err != nil {
		return internal.Condition{}, err
	}
	return c, nil
}

func (s *ConditionService) GetConditionsForPatient(ctx context.Context, patient string) (internal.Bundle, error) {
	id, err := internal.PatientSearchID(patient)
	if err != nil {
		return internal.Bundle{}, err
	}
	documents, err := s.repo.GetConditionsByPatient(ctx, "Patient/"+id)
	if err != nil {
		return internal.Bundle{}, err
	}
	total := len(documents)
	bundle := internal.Bundle{ResourceType: "Bundle", Type: "searchset", Total: &total}
	for _, data := range documents {
		c, err := decodeStoredCondition(data, "")
		if err != nil {
			return internal.Bundle{}, err
		}
		bundle.Entry = append(bundle.Entry, internal.BundleEntry{Resource: c})
	}
	return bundle, nil
}

func (s *ConditionService) GetConditionByID(ctx context.Context, id string) (internal.Condition, error) {
	if !internal.ValidID(id) {
		return internal.Condition{}, internal.Invalid("invalid condition id")
	}
	data, err := s.repo.GetConditionByID(ctx, id)
	if err != nil {
		return internal.Condition{}, err
	}
	return decodeStoredCondition(data, id)
}

func decodeStoredCondition(data []byte, expectedID string) (internal.Condition, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var c *internal.Condition
	if err := decoder.Decode(&c); err != nil {
		return internal.Condition{}, fmt.Errorf("decode stored resource: %w", err)
	}
	if c == nil {
		return internal.Condition{}, fmt.Errorf("stored resource is null")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return internal.Condition{}, fmt.Errorf("stored resource contains trailing data")
	}
	if !internal.ValidID(c.ID) || (expectedID != "" && c.ID != expectedID) {
		return internal.Condition{}, fmt.Errorf("stored resource id is missing, invalid, or mismatched")
	}
	if err := c.Validate(); err != nil {
		return internal.Condition{}, fmt.Errorf("invalid stored resource: %v", err)
	}
	return *c, nil
}

func (s *ConditionService) UpdateCondition(ctx context.Context, id string, resource internal.Condition, expectedVersion string) (internal.Condition, error) {
	if !internal.ValidID(id) || resource.ID != id {
		return internal.Condition{}, internal.Invalid("body id must match the resource id")
	}
	current, err := s.GetConditionByID(ctx, id)
	if err != nil {
		return internal.Condition{}, err
	}
	if expectedVersion != "" && expectedVersion != current.Meta.VersionID {
		return internal.Condition{}, internal.ErrPrecondition
	}
	return s.replaceCondition(ctx, current, resource)
}

func (s *ConditionService) replaceCondition(ctx context.Context, current, resource internal.Condition) (internal.Condition, error) {
	if resource.ID != current.ID {
		return internal.Condition{}, internal.Invalid("resource id cannot change")
	}
	if resource.Subject.Reference != current.Subject.Reference {
		return internal.Condition{}, internal.Invalid("subject.reference cannot change on an existing Condition")
	}
	if err := resource.Validate(); err != nil {
		return internal.Condition{}, err
	}
	n := 0
	if current.Meta.VersionID != "" {
		var err error
		n, err = strconv.Atoi(current.Meta.VersionID)
		if err != nil || n < 1 || n == int(^uint(0)>>1) {
			return internal.Condition{}, fmt.Errorf("invalid stored Condition version")
		}
	}
	resource.Meta = internal.Meta{
		VersionID:   strconv.Itoa(n + 1),
		LastUpdated: time.Now().UTC().Format(time.RFC3339Nano),
	}
	data, err := json.Marshal(resource)
	if err != nil {
		return internal.Condition{}, err
	}
	if err := s.repo.UpdateCondition(ctx, resource, data, current.Meta.VersionID); err != nil {
		return internal.Condition{}, err
	}
	return resource, nil
}

func (s *ConditionService) PatchCondition(ctx context.Context, id string, patchData []byte, expectedVersion string) (internal.Condition, error) {
	patch, err := jsonpatch.DecodePatch(patchData)
	if err != nil || bytes.Equal(bytes.TrimSpace(patchData), []byte("null")) {
		return internal.Condition{}, internal.Invalid("invalid JSON Patch document")
	}
	current, err := s.GetConditionByID(ctx, id)
	if err != nil {
		return internal.Condition{}, err
	}
	if expectedVersion != "" && expectedVersion != current.Meta.VersionID {
		return internal.Condition{}, internal.ErrPrecondition
	}
	document, err := json.Marshal(current)
	if err != nil {
		return internal.Condition{}, err
	}
	options := jsonpatch.NewApplyOptions()
	options.SupportNegativeIndices = false
	options.AccumulatedCopySizeLimit = 1 << 20
	patched, err := patch.ApplyWithOptions(document, options)
	if err != nil || len(patched) > 1<<20 {
		return internal.Condition{}, internal.Invalid("patch failed or resource exceeds 1 MiB")
	}
	var resource internal.Condition
	decoder := json.NewDecoder(bytes.NewReader(patched))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&resource); err != nil {
		return internal.Condition{}, internal.Invalid("patch produced an unsupported resource: %v", err)
	}
	return s.replaceCondition(ctx, current, resource)
}

func (s *ConditionService) DeleteCondition(ctx context.Context, id, version string) error {
	if !internal.ValidID(id) {
		return internal.Invalid("invalid resource id")
	}
	return s.repo.DeleteCondition(ctx, id, version)
}

func (s *ConditionService) GetConditionHistory(ctx context.Context, id string) (internal.Bundle, error) {
	if !internal.ValidID(id) {
		return internal.Bundle{}, internal.Invalid("invalid resource id")
	}
	versions, err := s.repo.GetConditionHistory(ctx, id)
	if err != nil {
		return internal.Bundle{}, err
	}
	return resourceHistoryBundle(versions, id, "Condition")
}

func (s *ConditionService) GetConditionVersion(ctx context.Context, id, version string) (json.RawMessage, internal.Meta, error) {
	if !internal.ValidID(id) || !internal.ValidID(version) {
		return nil, internal.Meta{}, internal.Invalid("invalid resource id or version")
	}
	entry, err := s.repo.GetConditionVersion(ctx, id, version)
	if err != nil {
		return nil, internal.Meta{}, err
	}
	if entry.Method == "DELETE" {
		return nil, internal.Meta{}, internal.ErrGone
	}
	return resourceVersionResource(entry, id, "Condition")
}
