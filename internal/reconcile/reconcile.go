package reconcile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"go-fhir-phase1/internal"
)

// Discrepancy records either a format difference that was cleanly reconciled
// or a true clinical disagreement between EMR-A and EMR-B that cannot be silently guessed.
type Discrepancy struct {
	Field      string `json:"field"`
	EMRAValue  string `json:"emrAValue"`
	EMRBValue  string `json:"emrBValue"`
	Resolution string `json:"resolution"`
	Severity   string `json:"severity"` // "reconciled" or "clinical_conflict"
}

// Result holds the reconciled FHIR R4 Bundle alongside every discrepancy found.
type Result struct {
	Bundle        internal.Bundle `json:"bundle"`
	Discrepancies []Discrepancy   `json:"discrepancies"`
	HasConflicts  bool            `json:"hasConflicts"`
}

// Reconcile merges two heterogeneous EMR exports into a single FHIR R4 Bundle
// while preserving provenance and surfacing any genuine clinical disagreements.
func Reconcile(a EMRAExport, b EMRBExport) (Result, error) {
	factA, err := NormalizeEMRA(a)
	if err != nil {
		return Result{}, err
	}
	factB, err := NormalizeEMRB(b)
	if err != nil {
		return Result{}, err
	}

	var discrepancies []Discrepancy
	hasConflicts := false
	addDiscrepancy := func(field, valA, valB, resolution, severity string) {
		if severity == "clinical_conflict" {
			hasConflicts = true
		}
		discrepancies = append(discrepancies, Discrepancy{
			Field:      field,
			EMRAValue:  valA,
			EMRBValue:  valB,
			Resolution: resolution,
			Severity:   severity,
		})
	}

	// 1. Identifiers: preserve all distinct system|value pairs (never strip leading zeros).
	identifiers := append([]internal.Identifier{}, factA.Identifiers...)
	identifiers = append(identifiers, factB.Identifiers...)
	addDiscrepancy(
		"patient.identifier",
		fmt.Sprintf("%s (%s)", a.MRN, a.AssigningAuthority),
		fmt.Sprintf("national:%s / mrn:%s", b.NationalID, b.ClinicMRN),
		"Preserved all scoped identifiers in Patient.identifier without stripping leading zeros",
		"reconciled",
	)

	// 2. Name reconciliation: merge family & given names, preserving richer given-name list.
	patientName := factA.Name
	if !strings.EqualFold(factA.Name.Family, factB.Name.Family) {
		addDiscrepancy("patient.name.family", factA.Name.Family, factB.Name.Family,
			"Family names disagree; flagged for manual review", "clinical_conflict")
	} else if len(factB.Name.Given) > len(patientName.Given) {
		patientName.Given = factB.Name.Given
	}

	// 3. BirthDate reconciliation (YYYY-MM-DD vs DD/MM/YYYY).
	if factA.BirthDate != factB.BirthDate {
		addDiscrepancy("patient.birthDate", factA.BirthDate, factB.BirthDate,
			"Birth dates disagree after ISO-8601 normalization", "clinical_conflict")
	} else if a.DOB != b.BirthDateDMY {
		addDiscrepancy("patient.birthDate", a.DOB, b.BirthDateDMY,
			"Normalized DD/MM/YYYY and YYYY-MM-DD to ISO-8601 "+factA.BirthDate, "reconciled")
	}

	// 4. Gender reconciliation ("F" vs "female").
	if factA.Gender != factB.Gender {
		addDiscrepancy("patient.gender", a.Sex, b.Gender,
			"Administrative genders disagree", "clinical_conflict")
	} else if !strings.EqualFold(a.Sex, b.Gender) {
		addDiscrepancy("patient.gender", a.Sex, b.Gender,
			"Normalized to FHIR R4 code "+factA.Gender, "reconciled")
	}

	// 5. Visit timestamp reconciliation (naive local + IANA TZ vs UTC instant).
	if !factA.VisitInstantUTC.Equal(factB.VisitInstantUTC) {
		addDiscrepancy(
			"observation.effectiveDateTime",
			factA.VisitInstantUTC.Format(time.RFC3339),
			factB.VisitInstantUTC.Format(time.RFC3339),
			"Visit instants differ by "+factA.VisitInstantUTC.Sub(factB.VisitInstantUTC).Abs().String(),
			"clinical_conflict",
		)
	} else {
		addDiscrepancy(
			"observation.effectiveDateTime",
			a.VisitTimestamp+" "+a.VisitTimezone,
			b.VisitUTC,
			"Verified both resolve to identical UTC instant "+factA.VisitInstantUTC.Format(time.RFC3339),
			"reconciled",
		)
	}

	// 6. Lab code reconciliation: canonical LOINC + preserve both source codings.
	if factA.CanonicalLOINC.Code != factB.CanonicalLOINC.Code {
		addDiscrepancy("observation.code", factA.CanonicalLOINC.Code, factB.CanonicalLOINC.Code,
			"Mapped LOINC concepts do not match", "clinical_conflict")
	} else if factA.SourceCoding.Code != factB.SourceCoding.Code {
		addDiscrepancy("observation.code", a.LocalTestCode, b.LabCode,
			"Unified under LOINC "+factA.CanonicalLOINC.Code+" while preserving source codings", "reconciled")
	}

	// 7. Numeric value & unit reconciliation (glucose mmol/L <-> mg/dL, creatinine umol/L <-> mg/dL).
	stA, stB := factA.Status, factB.Status
	rank := map[string]int{
		"preliminary": 1, "final": 2, "corrected": 3,
	}
	obsStatus := factA.Status
	canonicalVal, canonicalUnit, err := reconcileValue(factA, factB)
	if !hasConflicts && rank[stA] != rank[stB] {
		if rank[stB] > rank[stA] {
			obsStatus, canonicalUnit, canonicalVal = factB.Status, factB.UnitUCUM, factB.RawValueString
		}
		addDiscrepancy("Observation status",
			fmt.Sprintf("%s %s %s", factA.Status, factA.RawValueString, factA.UnitUCUM),
			fmt.Sprintf("%s %s %s", factB.Status, factB.RawValueString, factB.UnitUCUM),
			fmt.Sprintf("superseded by %s", obsStatus),
			"superseded",
		)
	} else if err != nil {
		addDiscrepancy(
			"observation.valueQuantity",
			fmt.Sprintf("%s %s", factA.RawValueString, factA.UnitUCUM),
			fmt.Sprintf("%s %s", factB.RawValueString, factB.UnitUCUM),
			err.Error(),
			"clinical_conflict",
		)
	} else if factA.UnitUCUM != factB.UnitUCUM {
		addDiscrepancy(
			"observation.valueQuantity",
			fmt.Sprintf("%s %s", factA.RawValueString, factA.UnitUCUM),
			fmt.Sprintf("%s %s", factB.RawValueString, factB.UnitUCUM),
			fmt.Sprintf("Equivalent within conversion tolerance; canonicalized to %s %s", canonicalVal, canonicalUnit),
			"reconciled",
		)
	}

	// Build reconciled FHIR R4 Patient & Observation.
	patientID := stableID("pt", factA.BirthDate+"|"+factA.Name.Family)
	obsID := stableID("obs", patientID+"|"+factA.CanonicalLOINC.Code+"|"+factA.VisitInstantUTC.Format(time.RFC3339))

	active := true
	patient := internal.Patient{
		ResourceType: "Patient",
		ID:           patientID,
		Identifier:   identifiers,
		Active:       &active,
		Name:         []internal.HumanName{patientName},
		Gender:       factA.Gender,
		BirthDate:    factA.BirthDate,
	}

	num := json.Number(canonicalVal)
	observation := internal.Observation{
		ResourceType: "Observation",
		ID:           obsID,
		Status:       obsStatus,
		Category: []internal.CodeableConcept{{
			Coding: []internal.Coding{{
				System:  "http://terminology.hl7.org/CodeSystem/observation-category",
				Code:    "laboratory",
				Display: "Laboratory",
			}},
		}},
		Code: internal.CodeableConcept{
			Coding: []internal.Coding{
				factA.CanonicalLOINC,
				factA.SourceCoding,
				factB.SourceCoding,
			},
			Text: factA.CanonicalLOINC.Display,
		},
		Subject:           internal.Reference{Reference: "Patient/" + patientID},
		EffectiveDateTime: factA.VisitInstantUTC.Format(time.RFC3339),
		ValueQuantity: &internal.Quantity{
			Value:  &num,
			Unit:   canonicalUnit,
			System: "http://unitsofmeasure.org",
			Code:   canonicalUnit,
		},
	}

	bundle := internal.Bundle{
		ResourceType: "Bundle",
		Type:         "transaction",
		Entry: []internal.BundleEntry{
			{
				FullUrl:  "urn:uuid:" + deterministicRefUUID("Patient", patientID),
				Resource: patient,
				Request:  &internal.BundleRequest{Method: "PUT", URL: "Patient/" + patientID},
			},
			{
				FullUrl:  "urn:uuid:" + deterministicRefUUID("Observation", obsID),
				Resource: observation,
				Request:  &internal.BundleRequest{Method: "PUT", URL: "Observation/" + obsID},
			},
		},
	}

	return Result{
		Bundle:        bundle,
		Discrepancies: discrepancies,
		HasConflicts:  hasConflicts,
	}, nil
}

// reconcileValue compares values across supported unit pairs per LOINC analyte:
// - Glucose (1558-6): mmol/L <-> mg/dL (factor 18.0182, tolerance 0.05 mmol/L)
// - Creatinine (2160-0): umol/L <-> mg/dL (factor 88.4, tolerance 2.0 umol/L)
func reconcileValue(a, b CanonicalFact) (string, string, error) {
	if a.UnitUCUM == b.UnitUCUM {
		if math.Abs(a.NumericValue-b.NumericValue) > 0.01 {
			return a.RawValueString, a.UnitUCUM, fmt.Errorf("values disagree (%s %s vs %s %s)", a.RawValueString, a.UnitUCUM, b.RawValueString, b.UnitUCUM)
		}
		return a.RawValueString, a.UnitUCUM, nil
	}

	var factor, tolerance float64
	var canonicalUnit string
	switch a.CanonicalLOINC.Code {
	case "1558-6": // Fasting glucose
		factor, tolerance, canonicalUnit = 18.0182, 0.05, "mmol/L"
	case "2160-0": // Serum creatinine
		factor, tolerance, canonicalUnit = 88.4, 2.0, "umol/L"
	default:
		return a.RawValueString, a.UnitUCUM, fmt.Errorf("incompatible units (%s vs %s)", a.UnitUCUM, b.UnitUCUM)
	}

	toCanonical := func(val float64, unit string) (float64, error) {
		switch unit {
		case canonicalUnit:
			return val, nil
		case "mg/dL":
			if canonicalUnit == "mmol/L" {
				return val / factor, nil
			}
			return val * factor, nil
		default:
			return 0, fmt.Errorf("cannot compare incompatible units %q", unit)
		}
	}

	aCanon, errA := toCanonical(a.NumericValue, a.UnitUCUM)
	bCanon, errB := toCanonical(b.NumericValue, b.UnitUCUM)
	if errA != nil || errB != nil {
		return a.RawValueString, a.UnitUCUM, fmt.Errorf("incompatible units (%s vs %s)", a.UnitUCUM, b.UnitUCUM)
	}
	if math.Abs(aCanon-bCanon) > tolerance {
		return a.RawValueString, a.UnitUCUM, fmt.Errorf("values disagree after unit conversion (%.2f %s vs %.2f %s)", aCanon, canonicalUnit, bCanon, canonicalUnit)
	}
	if a.UnitUCUM == canonicalUnit {
		return a.RawValueString, canonicalUnit, nil
	}
	return b.RawValueString, canonicalUnit, nil
}

func stableID(prefix, seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return prefix + "-" + hex.EncodeToString(sum[:8])
}

func deterministicRefUUID(kind, id string) string {
	sum := sha256.Sum256([]byte(kind + "\x1f" + id))
	var b [16]byte
	copy(b[:], sum[:16])
	b[6] = (b[6] & 0x0f) | 0x50
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
