package reconcile

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go-fhir-phase1/internal"
)

// EMRAExport represents a legacy hospital export (e.g., HL7/OpenMRS-style CSV/JSON).
// Notice: string numbers, local test codes, "Last, First M." names, single-letter sex,
// and naive timestamps paired with an IANA timezone name.
type EMRAExport struct {
	MRN                string `json:"mrn"`
	AssigningAuthority string `json:"assigning_authority"`
	PatientName        string `json:"patient_name"`
	DOB                string `json:"dob"`
	Sex                string `json:"sex"`
	VisitTimestamp     string `json:"visit_timestamp"`
	VisitTimezone      string `json:"visit_timezone"`
	LocalTestCode      string `json:"local_test_code"`
	LocalTestName      string `json:"local_test_name"`
	ResultValue        string `json:"result_value"`
	UnitText           string `json:"unit_text"`
	ResultStatus       string `json:"result_status"`
}

// EMRBExport represents a modern cloud-clinic proprietary export.
// Notice: national ID + stripped MRN, DD/MM/YYYY birth dates, UTC ISO timestamps,
// LOINC codes, float/numeric JSON values, and mg/dL units.
type EMRBExport struct {
	NationalID    string      `json:"national_id"`
	ClinicMRN     string      `json:"clinic_mrn"`
	FirstName     string      `json:"first_name"`
	LastName      string      `json:"last_name"`
	BirthDateDMY  string      `json:"birth_date_dmy"`
	Gender        string      `json:"gender"`
	VisitUTC      string      `json:"visit_utc"`
	CodingSystem  string      `json:"coding_system"`
	LabCode       string      `json:"lab_code"`
	LabDisplay    string      `json:"lab_display"`
	NumericValue  json.Number `json:"numeric_value"`
	Units         string      `json:"units"`
	WorkflowState string      `json:"workflow_state"`
}

// CanonicalFact is the source-preserving intermediate model before reconciliation.
type CanonicalFact struct {
	SourceSystem    string
	Identifiers     []internal.Identifier
	Name            internal.HumanName
	BirthDate       string
	Gender          string
	VisitInstantUTC time.Time
	SourceCoding    internal.Coding
	CanonicalLOINC  internal.Coding
	NumericValue    float64
	RawValueString  string
	UnitUCUM        string
	Status          string
}

var localToLOINC = map[string]internal.Coding{
	"GLUC_FAST": {System: "http://loinc.org", Code: "1558-6", Display: "Fasting glucose [Mass/volume] in Serum or Plasma"},
	"HBA1C_PCT": {System: "http://loinc.org", Code: "4548-4", Display: "Hemoglobin A1c/Hemoglobin.total in Blood"},
	"CREAT_SER": {System: "http://loinc.org", Code: "2160-0", Display: "Creatinine [Mass/volume] in Serum or Plasma"},
}

var loincCatalog = map[string]internal.Coding{
	"1558-6": {System: "http://loinc.org", Code: "1558-6", Display: "Fasting glucose [Mass/volume] in Serum or Plasma"},
	"4548-4": {System: "http://loinc.org", Code: "4548-4", Display: "Hemoglobin A1c/Hemoglobin.total in Blood"},
	"2160-0": {System: "http://loinc.org", Code: "2160-0", Display: "Creatinine [Mass/volume] in Serum or Plasma"},
}

// NormalizeEMRA maps a legacy hospital export into CanonicalFact without stripping
// leading zeros or losing original coding/timezone provenance.
func NormalizeEMRA(a EMRAExport) (CanonicalFact, error) {
	if strings.TrimSpace(a.MRN) == "" {
		return CanonicalFact{}, fmt.Errorf("emr-a: missing mrn")
	}
	loc, err := time.LoadLocation(a.VisitTimezone)
	if err != nil {
		return CanonicalFact{}, fmt.Errorf("emr-a: invalid timezone %q: %w", a.VisitTimezone, err)
	}
	visitLocal, err := time.ParseInLocation("2006-01-02 15:04:05", a.VisitTimestamp, loc)
	if err != nil {
		return CanonicalFact{}, fmt.Errorf("emr-a: invalid visit_timestamp %q: %w", a.VisitTimestamp, err)
	}
	if _, err := time.Parse("2006-01-02", a.DOB); err != nil {
		return CanonicalFact{}, fmt.Errorf("emr-a: invalid dob %q: %w", a.DOB, err)
	}
	val, err := strconv.ParseFloat(strings.TrimSpace(a.ResultValue), 64)
	if err != nil {
		return CanonicalFact{}, fmt.Errorf("emr-a: invalid result_value %q: %w", a.ResultValue, err)
	}

	loinc, ok := localToLOINC[a.LocalTestCode]
	if !ok {
		return CanonicalFact{}, fmt.Errorf("emr-a: unmapped local_test_code %q", a.LocalTestCode)
	}

	authority := a.AssigningAuthority
	if authority == "" {
		authority = "urn:emr-a:mrn"
	} else {
		authority = "https://example.org/emr-a/" + strings.ToLower(authority)
	}

	return CanonicalFact{
		SourceSystem: "EMR-A",
		Identifiers: []internal.Identifier{{
			System: authority,
			Value:  a.MRN, // Leading zeros preserved intentionally.
		}},
		Name:            parseCommaName(a.PatientName),
		BirthDate:       a.DOB,
		Gender:          normalizeGender(a.Sex),
		VisitInstantUTC: visitLocal.UTC(),
		SourceCoding: internal.Coding{
			System:  "https://example.org/emr-a/lab-codes",
			Code:    a.LocalTestCode,
			Display: a.LocalTestName,
		},
		CanonicalLOINC: loinc,
		NumericValue:   val,
		RawValueString: strings.TrimSpace(a.ResultValue),
		UnitUCUM:       normalizeUnit(a.UnitText),
		Status:         normalizeStatus(a.ResultStatus),
	}, nil
}

// NormalizeEMRB maps a modern cloud clinic export into CanonicalFact.
func NormalizeEMRB(b EMRBExport) (CanonicalFact, error) {
	if strings.TrimSpace(b.NationalID) == "" && strings.TrimSpace(b.ClinicMRN) == "" {
		return CanonicalFact{}, fmt.Errorf("emr-b: missing patient identifiers")
	}
	visitUTC, err := time.Parse(time.RFC3339, b.VisitUTC)
	if err != nil {
		return CanonicalFact{}, fmt.Errorf("emr-b: invalid visit_utc %q: %w", b.VisitUTC, err)
	}
	dob, err := time.Parse("02/01/2006", b.BirthDateDMY)
	if err != nil {
		return CanonicalFact{}, fmt.Errorf("emr-b: invalid birth_date_dmy %q: %w", b.BirthDateDMY, err)
	}
	val, err := b.NumericValue.Float64()
	if err != nil {
		return CanonicalFact{}, fmt.Errorf("emr-b: invalid numeric_value %q: %w", b.NumericValue, err)
	}
	loinc, ok := loincCatalog[b.LabCode]
	if !ok {
		return CanonicalFact{}, fmt.Errorf("emr-b: unsupported LOINC code %q", b.LabCode)
	}

	var ids []internal.Identifier
	if b.NationalID != "" {
		ids = append(ids, internal.Identifier{
			System: "https://example.org/national-id",
			Value:  b.NationalID,
		})
	}
	if b.ClinicMRN != "" {
		ids = append(ids, internal.Identifier{
			System: "https://example.org/emr-b/clinic-mrn",
			Value:  b.ClinicMRN,
		})
	}

	return CanonicalFact{
		SourceSystem: "EMR-B",
		Identifiers:  ids,
		Name: internal.HumanName{
			Use:    "official",
			Family: strings.TrimSpace(b.LastName),
			Given:  []string{strings.TrimSpace(b.FirstName)},
		},
		BirthDate:       dob.Format("2006-01-02"),
		Gender:          normalizeGender(b.Gender),
		VisitInstantUTC: visitUTC.UTC(),
		SourceCoding: internal.Coding{
			System:  "https://example.org/emr-b/lab-codes",
			Code:    b.LabCode,
			Display: b.LabDisplay,
		},
		CanonicalLOINC: loinc,
		NumericValue:   val,
		RawValueString: b.NumericValue.String(),
		UnitUCUM:       normalizeUnit(b.Units),
		Status:         normalizeStatus(b.WorkflowState),
	}, nil
}

func parseCommaName(raw string) internal.HumanName {
	parts := strings.SplitN(raw, ",", 2)
	if len(parts) != 2 {
		return internal.HumanName{Use: "official", Family: strings.TrimSpace(raw)}
	}
	family := strings.TrimSpace(parts[0])
	given := strings.Fields(strings.TrimSpace(parts[1]))
	return internal.HumanName{Use: "official", Family: family, Given: given}
}

func normalizeGender(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "m", "male":
		return "male"
	case "f", "female":
		return "female"
	case "o", "other":
		return "other"
	default:
		return "unknown"
	}
}

func normalizeStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "f", "final", "finalized", "verified", "complete", "completed":
		return "final"
	case "p", "prelim", "preliminary":
		return "preliminary"
	case "c", "amended", "corrected":
		return "corrected"
	default:
		return "unknown"
	}
}

func normalizeUnit(raw string) string {
	switch strings.TrimSpace(raw) {
	case "mmol/L", "mmol/l":
		return "mmol/L"
	case "mg/dL", "mg/dl":
		return "mg/dL"
	case "umol/L", "umol/l", "µmol/L", "µmol/l":
		return "umol/L"
	case "%":
		return "%"
	default:
		return strings.TrimSpace(raw)
	}
}
