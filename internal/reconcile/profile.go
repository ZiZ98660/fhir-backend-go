package reconcile

import (
	"fmt"

	"go-fhir-phase1/internal"
)

// ProfileCheck records the result of validating the reconciled bundle against
// a stated FHIR R4 / US Core Laboratory Observation Profile requirement.
type ProfileCheck struct {
	Rule   string `json:"rule"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// ValidateFHIRProfile checks a reconciled Bundle against FHIR R4 and US Core
// Laboratory Result Observation Profile expectations.
func ValidateFHIRProfile(bundle internal.Bundle) []ProfileCheck {
	var checks []ProfileCheck
	record := func(rule string, ok bool, detail string) {
		checks = append(checks, ProfileCheck{Rule: rule, Passed: ok, Detail: detail})
	}

	record(
		"Bundle.type == transaction with Patient & Observation",
		bundle.ResourceType == "Bundle" && bundle.Type == "transaction" && len(bundle.Entry) == 2,
		fmt.Sprintf("type=%s entries=%d", bundle.Type, len(bundle.Entry)),
	)

	var patient *internal.Patient
	var obs *internal.Observation
	for _, entry := range bundle.Entry {
		switch res := entry.Resource.(type) {
		case internal.Patient:
			p := res
			patient = &p
		case internal.Observation:
			o := res
			obs = &o
		}
	}

	if patient == nil {
		record("Patient resource present", false, "missing Patient entry")
	} else {
		err := patient.Validate()
		record("Patient.Validate() (FHIR R4 core)", err == nil, errStr(err))

		hasScopedIDs := len(patient.Identifier) >= 2
		for _, id := range patient.Identifier {
			if id.System == "" || id.Value == "" {
				hasScopedIDs = false
			}
		}
		record("Patient.identifier preserves scoped IDs from both EMRs", hasScopedIDs,
			fmt.Sprintf("count=%d", len(patient.Identifier)))

		hasName := len(patient.Name) > 0 && patient.Name[0].Family != "" && len(patient.Name[0].Given) > 0
		record("Patient.name has family and given", hasName, fmt.Sprintf("names=%d", len(patient.Name)))
	}

	if obs == nil {
		record("Observation resource present", false, "missing Observation entry")
	} else {
		err := obs.Validate()
		record("Observation.Validate() (FHIR R4 core)", err == nil, errStr(err))

		hasLabCat := false
		for _, cat := range obs.Category {
			for _, c := range cat.Coding {
				if c.System == "http://terminology.hl7.org/CodeSystem/observation-category" && c.Code == "laboratory" {
					hasLabCat = true
				}
			}
		}
		record("Observation.category == laboratory (US Core Lab)", hasLabCat, "http://terminology.hl7.org/CodeSystem/observation-category#laboratory")

		hasLOINC := false
		for _, c := range obs.Code.Coding {
			if c.System == "http://loinc.org" && c.Code != "" {
				hasLOINC = true
			}
		}
		record("Observation.code includes canonical LOINC + source provenance", hasLOINC && len(obs.Code.Coding) >= 2,
			fmt.Sprintf("codings=%d", len(obs.Code.Coding)))

		validInstant := internal.ValidLabInstant(obs.EffectiveDateTime)
		record("Observation.effectiveDateTime is a valid FHIR instant with TZ", validInstant, obs.EffectiveDateTime)

		validUCUM := obs.ValueQuantity != nil && obs.ValueQuantity.System == "http://unitsofmeasure.org" && obs.ValueQuantity.Code != "" && obs.ValueQuantity.Value != nil
		record("Observation.valueQuantity uses UCUM system + exact decimal", validUCUM,
			fmt.Sprintf("system=http://unitsofmeasure.org code=%s", safeUnit(obs.ValueQuantity)))
	}

	return checks
}

func errStr(err error) string {
	if err == nil {
		return "ok"
	}
	return err.Error()
}

func safeUnit(q *internal.Quantity) string {
	if q == nil {
		return ""
	}
	return q.Code
}
