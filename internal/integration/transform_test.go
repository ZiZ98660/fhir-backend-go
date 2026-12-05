package integration

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go-fhir-phase1/internal"
)

func TestBuildTransactionBundle(t *testing.T) {
	raw := sample(t)
	result, err := DecodeResult(raw)
	if err != nil {
		t.Fatalf("failed to decode sample: %v", err)
	}

	scope := Scope{TenantID: "synthetic-demo", SourceID: "synthetic-lis"}
	patientID := "p1"
	issuedAt := time.Date(2026, 11, 8, 9, 30, 0, 0, time.UTC)

	bundleBytes, obsID, reportID, err := BuildTransactionBundle(scope, patientID, result, issuedAt)
	if err != nil {
		t.Fatalf("BuildTransactionBundle failed: %v", err)
	}

	if obsID == "" || reportID == "" {
		t.Fatalf("expected non-empty resource IDs, got obs=%q, report=%q", obsID, reportID)
	}

	var bundle struct {
		ResourceType string `json:"resourceType"`
		Type         string `json:"type"`
		Entry        []struct {
			FullUrl  string                   `json:"fullUrl"`
			Resource json.RawMessage          `json:"resource"`
			Request  *internal.BundleRequest  `json:"request"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(bundleBytes, &bundle); err != nil {
		t.Fatalf("failed to unmarshal generated bundle: %v", err)
	}

	if bundle.ResourceType != "Bundle" || bundle.Type != "transaction" {
		t.Fatalf("invalid bundle type: %+v", bundle)
	}
	if len(bundle.Entry) != 2 {
		t.Fatalf("expected 2 entries in bundle, got %d", len(bundle.Entry))
	}

	// Verify Observation alignment: FullUrl == urn:uuid:{obsID}, Resource.ID == obsID, Request.URL == Observation/{obsID}, and scoped identifier.
	var obs internal.Observation
	if err := json.Unmarshal(bundle.Entry[0].Resource, &obs); err != nil {
		t.Fatalf("unmarshal observation: %v", err)
	}
	if bundle.Entry[0].FullUrl != "urn:uuid:"+obsID || obs.ID != obsID || bundle.Entry[0].Request.URL != "Observation/"+obsID || bundle.Entry[0].Request.Method != "PUT" {
		t.Fatalf("observation identity mismatch: fullUrl=%q id=%q req=%+v", bundle.Entry[0].FullUrl, obs.ID, bundle.Entry[0].Request)
	}
	wantNS := "https://example.org/synthetic-demo/synthetic-lis/results"
	if len(obs.Identifier) != 1 || obs.Identifier[0].System != wantNS || obs.Identifier[0].Value != result.ResultID {
		t.Fatalf("unexpected observation identifier: %+v", obs.Identifier)
	}

	// Verify DiagnosticReport alignment, identifier, LAB category, and urn:uuid result link.
	var report internal.DiagnosticReport
	if err := json.Unmarshal(bundle.Entry[1].Resource, &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if bundle.Entry[1].FullUrl != "urn:uuid:"+reportID || report.ID != reportID || bundle.Entry[1].Request.URL != "DiagnosticReport/"+reportID {
		t.Fatalf("report identity mismatch: fullUrl=%q id=%q req=%+v", bundle.Entry[1].FullUrl, report.ID, bundle.Entry[1].Request)
	}
	if len(report.Identifier) != 1 || report.Identifier[0].System != wantNS || report.Identifier[0].Value != result.ResultID {
		t.Fatalf("unexpected report identifier: %+v", report.Identifier)
	}
	if len(report.Category) != 1 || len(report.Category[0].Coding) != 1 || report.Category[0].Coding[0].Code != "LAB" {
		t.Fatalf("expected LAB category on DiagnosticReport, got %+v", report.Category)
	}
	if len(report.Result) != 1 || report.Result[0].Reference != bundle.Entry[0].FullUrl {
		t.Fatalf("report result reference mismatch: %+v", report.Result)
	}
	if !strings.Contains(string(bundleBytes), `"value":5.20`) {
		t.Fatalf("decimal precision lost in bundle: %s", bundleBytes)
	}

	// Verify deterministic IDs on repeat, and distinct IDs/namespaces across scopes.
	bundleBytes2, obsID2, reportID2, err := BuildTransactionBundle(scope, patientID, result, issuedAt)
	if err != nil {
		t.Fatalf("BuildTransactionBundle repeat failed: %v", err)
	}
	if obsID != obsID2 || reportID != reportID2 || string(bundleBytes) != string(bundleBytes2) {
		t.Fatalf("transformation is not deterministic")
	}
	_, otherObsID, _, err := BuildTransactionBundle(Scope{TenantID: "other-tenant", SourceID: "synthetic-lis"}, patientID, result, issuedAt)
	if err != nil || otherObsID == obsID {
		t.Fatalf("expected distinct IDs across scopes, err=%v", err)
	}

	// Check invalid patient and invalid scope
	if _, _, _, err := BuildTransactionBundle(scope, "invalid id with spaces", result, issuedAt); err == nil {
		t.Fatalf("expected error for invalid patient id")
	}
	if _, _, _, err := BuildTransactionBundle(Scope{TenantID: "bad scope", SourceID: "synthetic-lis"}, patientID, result, issuedAt); err == nil {
		t.Fatalf("expected error for invalid scope")
	}
}
