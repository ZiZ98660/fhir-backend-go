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

type PatientService struct{ repo repository.PatientStore }

func NewPatientService(repo repository.PatientStore) *PatientService {
	return &PatientService{repo: repo}
}

func (s *PatientService) CreatePatient(ctx context.Context, p internal.Patient) (internal.Patient, error) {
	if err := p.Validate(); err != nil {
		return internal.Patient{}, err
	}
	p.ID = "pt-" + rand.Text()
	p.Meta = internal.Meta{
		VersionID:   "1",
		LastUpdated: time.Now().UTC().Format(time.RFC3339Nano),
	}
	data, err := json.Marshal(p)
	if err != nil {
		return internal.Patient{}, err
	}
	if err := s.repo.SavePatient(ctx, p, data); err != nil {
		return internal.Patient{}, err
	}
	return p, nil
}

func (s *PatientService) UpdatePatient(ctx context.Context, id string, p internal.Patient, version string) (internal.Patient, error) {
	if !internal.ValidID(id) {
		return internal.Patient{}, internal.Invalid("valid patient id is required")
	}
	if p.ID != id {
		return internal.Patient{}, internal.Invalid("body id must match the patient id in the URL")
	}
	if err := p.Validate(); err != nil {
		return internal.Patient{}, err
	}
	current, err := s.GetPatientByID(ctx, id)
	if err != nil {
		return internal.Patient{}, err
	}
	if version != "" && version != current.Meta.VersionID {
		return internal.Patient{}, internal.ErrPrecondition
	}
	return s.replacePatient(ctx, current, p)
}

func (s *PatientService) replacePatient(ctx context.Context, current, p internal.Patient) (internal.Patient, error) {
	if p.ID != current.ID {
		return internal.Patient{}, internal.Invalid("body id must match the patient id in the URL")
	}
	if err := p.Validate(); err != nil {
		return internal.Patient{}, err
	}
	n := 0
	if current.Meta.VersionID != "" {
		var err error
		n, err = strconv.Atoi(current.Meta.VersionID)
		if err != nil || n < 1 || n == int(^uint(0)>>1) {
			return internal.Patient{}, fmt.Errorf("invalid stored patient version")
		}
	}
	p.Meta = internal.Meta{
		VersionID:   strconv.Itoa(n + 1),
		LastUpdated: time.Now().UTC().Format(time.RFC3339Nano),
	}
	data, err := json.Marshal(p)
	if err != nil {
		return internal.Patient{}, err
	}
	if err := s.repo.UpdatePatient(ctx, p, data, current.Meta.VersionID); err != nil {
		return internal.Patient{}, err
	}
	return p, nil
}

func (s *PatientService) PatchPatient(ctx context.Context, id string, patchData []byte, version string) (internal.Patient, error) {
	patch, err := jsonpatch.DecodePatch(patchData)
	if err != nil || bytes.Equal(bytes.TrimSpace(patchData), []byte("null")) {
		return internal.Patient{}, internal.Invalid("invalid JSON Patch document")
	}
	current, err := s.GetPatientByID(ctx, id)
	if err != nil {
		return internal.Patient{}, err
	}
	if version != "" && version != current.Meta.VersionID {
		return internal.Patient{}, internal.ErrPrecondition
	}
	document, err := json.Marshal(current)
	if err != nil {
		return internal.Patient{}, err
	}
	options := jsonpatch.NewApplyOptions()
	options.SupportNegativeIndices = false
	options.AccumulatedCopySizeLimit = 1 << 20
	patched, err := patch.ApplyWithOptions(document, options)
	if err != nil {
		return internal.Patient{}, internal.Invalid("JSON Patch could not be applied")
	}
	if len(patched) > 1<<20 {
		return internal.Patient{}, internal.Invalid("patched patient is too large")
	}
	var p internal.Patient
	decoder := json.NewDecoder(bytes.NewReader(patched))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return internal.Patient{}, internal.Invalid("patch produced an unsupported patient: %v", err)
	}
	return s.replacePatient(ctx, current, p)
}

func (s *PatientService) SearchPatients(ctx context.Context, identifier, searchTerm string) (internal.Bundle, error) {
	documents, err := s.repo.SearchPatients(ctx, identifier, searchTerm)
	if err != nil {
		return internal.Bundle{}, err
	}
	total := len(documents)
	bundle := internal.Bundle{ResourceType: "Bundle", Type: "searchset", Total: &total}
	for _, data := range documents {
		p, err := decodeStoredPatient(data, "")
		if err != nil {
			return internal.Bundle{}, err
		}
		bundle.Entry = append(bundle.Entry, internal.BundleEntry{Resource: p})
	}
	return bundle, nil
}

func (s *PatientService) GetPatientByID(ctx context.Context, id string) (internal.Patient, error) {
	if !internal.ValidID(id) {
		return internal.Patient{}, internal.Invalid("invalid patient id")
	}
	data, err := s.repo.GetPatientByID(ctx, id)
	if err != nil {
		return internal.Patient{}, err
	}
	return decodeStoredPatient(data, id)
}

func decodeStoredPatient(data []byte, expectedID string) (internal.Patient, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var p *internal.Patient
	if err := decoder.Decode(&p); err != nil {
		return internal.Patient{}, fmt.Errorf("decode stored resource: %w", err)
	}
	if p == nil {
		return internal.Patient{}, fmt.Errorf("stored resource is null")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return internal.Patient{}, fmt.Errorf("stored resource contains trailing data")
	}
	if !internal.ValidID(p.ID) || (expectedID != "" && p.ID != expectedID) {
		return internal.Patient{}, fmt.Errorf("stored resource id is missing, invalid, or mismatched")
	}
	if err := p.Validate(); err != nil {
		return internal.Patient{}, fmt.Errorf("invalid stored resource: %v", err)
	}
	return *p, nil
}

func (s *PatientService) DeletePatient(ctx context.Context, id, expectedVersion string) error {
	if !internal.ValidID(id) {
		return internal.Invalid("valid patient id is required")
	}
	return s.repo.DeletePatient(ctx, id, expectedVersion)
}

func (s *PatientService) GetPatientHistory(ctx context.Context, id string) (internal.Bundle, error) {
	if !internal.ValidID(id) {
		return internal.Bundle{}, internal.Invalid("invalid patient id")
	}
	versions, err := s.repo.GetPatientHistory(ctx, id)
	if err != nil {
		return internal.Bundle{}, err
	}
	return resourceHistoryBundle(versions, id, "Patient")
}

func (s *PatientService) GetPatientVersion(ctx context.Context, id, version string) (json.RawMessage, internal.Meta, error) {
	if !internal.ValidID(id) || !internal.ValidID(version) {
		return nil, internal.Meta{}, internal.Invalid("invalid patient id or version")
	}
	entry, err := s.repo.GetPatientVersion(ctx, id, version)
	if err != nil {
		return nil, internal.Meta{}, err
	}
	if entry.Method == "DELETE" {
		return nil, internal.Meta{}, internal.ErrGone
	}
	return resourceVersionResource(entry, id, "Patient")
}
