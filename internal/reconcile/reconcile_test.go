package reconcile

import (
	"encoding/json"
	"testing"

	"go-fhir-phase1/internal"
)

func sampleEMRA() EMRAExport {
	return EMRAExport{
		MRN:                "00042",
		AssigningAuthority: "HOSP_A_MRN",
		PatientName:        "O'Connor, Sarah J.",
		DOB:                "1988-03-15",
		Sex:                "F",
		VisitTimestamp:     "2026-11-28 14:30:00",
		VisitTimezone:      "America/New_York",
		LocalTestCode:      "GLUC_FAST",
		LocalTestName:      "Fasting Blood Glucose",
		ResultValue:        "5.20",
		UnitText:           "mmol/L",
		ResultStatus:       "F",
	}
}

func sampleEMRB() EMRBExport {
	return EMRBExport{
		NationalID:    "NAT-99102",
		ClinicMRN:     "42",
		FirstName:     "Sarah",
		LastName:      "O'Connor",
		BirthDateDMY:  "15/03/1988",
		Gender:        "female",
		VisitUTC:      "2026-11-28T19:30:00Z", // Same instant as 14:30:00 America/New_York
		CodingSystem:  "LOINC",
		LabCode:       "1558-6",
		LabDisplay:    "Glucose [Mass/volume] in Serum or Plasma --fasting",
		NumericValue:  json.Number("93.7"), // 5.20 mmol/L * 18.0182 = 93.69464 mg/dL
		Units:         "mg/dL",
		WorkflowState: "verified",
	}
}

func TestReconcileEquivalentDifferentFormats(t *testing.T) {
	res, err := Reconcile(sampleEMRA(), sampleEMRB())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.HasConflicts {
		t.Fatalf("expected zero clinical conflicts, got discrepancies: %+v", res.Discrepancies)
	}

	checks := ValidateFHIRProfile(res.Bundle)
	for _, c := range checks {
		if !c.Passed {
			t.Errorf("FHIR profile check failed: %s (%s)", c.Rule, c.Detail)
		}
	}

	// Verify leading zeros in MRN were never stripped.
	patient := res.Bundle.Entry[0].Resource.(internal.Patient)
	if patient.Identifier[0].Value != "00042" {
		t.Fatalf("expected preserved leading zeros '00042', got %q", patient.Identifier[0].Value)
	}

	// Verify Observation preserves both LOINC and both local source codings.
	obs := res.Bundle.Entry[1].Resource.(internal.Observation)
	if len(obs.Code.Coding) != 3 {
		t.Fatalf("expected 3 codings (LOINC + EMR-A + EMR-B), got %d", len(obs.Code.Coding))
	}
	if obs.ValueQuantity.Value.String() != "5.20" {
		t.Fatalf("expected exact decimal '5.20', got %q", obs.ValueQuantity.Value.String())
	}
}

func TestReconcileDetectsClinicalDisagreements(t *testing.T) {
	a := sampleEMRA()
	b := sampleEMRB()
	b.Gender = "male"                   // Disagrees with EMR-A "F"
	b.NumericValue = json.Number("210") // ~11.65 mmol/L, disagrees with 5.20 mmol/L
	b.VisitUTC = "2026-11-28T21:00:00Z" // Off by 90 minutes

	res, err := Reconcile(a, b)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.HasConflicts {
		t.Fatal("expected HasConflicts=true when systems disagree on gender, value, and visit time")
	}

	conflictCount := 0
	for _, d := range res.Discrepancies {
		if d.Severity == "clinical_conflict" {
			conflictCount++
		}
	}
	if conflictCount != 3 {
		t.Fatalf("expected 3 clinical_conflict entries, got %d: %+v", conflictCount, res.Discrepancies)
	}
}

func TestReconcileCreatinineAcrossUnits(t *testing.T) {
	a := sampleEMRA()
	a.LocalTestCode = "CREAT_SER"
	a.LocalTestName = "Serum Creatinine"
	a.ResultValue = "88.4"
	a.UnitText = "umol/L"

	b := sampleEMRB()
	b.LabCode = "2160-0"
	b.LabDisplay = "Creatinine [Mass/volume] in Serum or Plasma"
	b.NumericValue = json.Number("1.00")
	b.Units = "mg/dL"
	b.WorkflowState = "finalized"

	res, err := Reconcile(a, b)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.HasConflicts {
		t.Fatalf("expected zero conflicts for equivalent creatinine, got: %+v", res.Discrepancies)
	}
	for _, c := range ValidateFHIRProfile(res.Bundle) {
		if !c.Passed {
			t.Errorf("FHIR profile check failed: %s (%s)", c.Rule, c.Detail)
		}
	}
}

func TestReconcileLifeCycle(t *testing.T) {
	a, b := sampleEMRA(), sampleEMRB()
	a.ResultStatus, a.ResultValue = "P", "5.80"
	if r, err := Reconcile(a, b); err != nil || r.HasConflicts {
		t.Fatal("prelim->final")
	}
	a.ResultStatus, b.WorkflowState = "F", "corrected"
	if r, err := Reconcile(a, b); err != nil || r.HasConflicts {
		t.Fatal("prelim->final")
	}
	b.Gender = "male"
	if r, err := Reconcile(a, b); err != nil || !r.HasConflicts {
		t.Fatal("prelim->final")
	}
}
