package main

import (
	"encoding/json"
	"fmt"
	"log"

	"go-fhir-phase1/internal/reconcile"
)

func main() {
	emrA := reconcile.EMRAExport{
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

	emrB := reconcile.EMRBExport{
		NationalID:    "NAT-99102",
		ClinicMRN:     "42",
		FirstName:     "Sarah",
		LastName:      "O'Connor",
		BirthDateDMY:  "15/03/1988",
		Gender:        "female",
		VisitUTC:      "2026-11-28T19:30:00Z",
		CodingSystem:  "LOINC",
		LabCode:       "1558-6",
		LabDisplay:    "Glucose [Mass/volume] in Serum or Plasma --fasting",
		NumericValue:  json.Number("93.7"),
		Units:         "mg/dL",
		WorkflowState: "verified",
	}

	fmt.Println("=== SCENARIO 1: Equivalent Clinical Facts, Different Export Formats ===")
	runScenario(emrA, emrB)

	fmt.Println("\n=== SCENARIO 2: Edge-Case Clinical Disagreement (Gender + Lab Value + Visit Time) ===")
	emrBConflict := emrB
	emrBConflict.Gender = "male"
	emrBConflict.NumericValue = json.Number("210.0")
	emrBConflict.VisitUTC = "2026-11-28T21:00:00Z"
	runScenario(emrA, emrBConflict)
}

func runScenario(a reconcile.EMRAExport, b reconcile.EMRBExport) {
	res, err := reconcile.Reconcile(a, b)
	if err != nil {
		log.Fatalf("reconcile failed: %v", err)
	}

	fmt.Printf("Conflicts detected: %v\n", res.HasConflicts)
	for _, d := range res.Discrepancies {
		fmt.Printf("  [%s] %s | EMR-A: %q vs EMR-B: %q -> %s\n",
			d.Severity, d.Field, d.EMRAValue, d.EMRBValue, d.Resolution)
	}

	fmt.Println("\nFHIR R4 / US Core Lab Profile Verification:")
	for _, c := range reconcile.ValidateFHIRProfile(res.Bundle) {
		mark := "PASS"
		if !c.Passed {
			mark = "FAIL"
		}
		fmt.Printf("  [%s] %s (%s)\n", mark, c.Rule, c.Detail)
	}

	out, _ := json.MarshalIndent(res.Bundle, "", "  ")
	fmt.Printf("\nReconciled FHIR R4 Bundle:\n%s\n", string(out))
}
