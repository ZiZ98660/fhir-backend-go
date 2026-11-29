package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandleReconcileEndpoint(t *testing.T) {
	payload := `{
		"emrA": {
			"mrn": "00042",
			"assigning_authority": "HOSP_A_MRN",
			"patient_name": "O'Connor, Sarah J.",
			"dob": "1988-03-15",
			"sex": "F",
			"visit_timestamp": "2026-11-28 14:30:00",
			"visit_timezone": "America/New_York",
			"local_test_code": "GLUC_FAST",
			"local_test_name": "Fasting Blood Glucose",
			"result_value": "5.20",
			"unit_text": "mmol/L",
			"result_status": "F"
		},
		"emrB": {
			"national_id": "NAT-99102",
			"clinic_mrn": "42",
			"first_name": "Sarah",
			"last_name": "O'Connor",
			"birth_date_dmy": "15/03/1988",
			"gender": "female",
			"visit_utc": "2026-11-28T19:30:00Z",
			"coding_system": "LOINC",
			"lab_code": "1558-6",
			"lab_display": "Glucose [Mass/volume] in Serum or Plasma --fasting",
			"numeric_value": 93.7,
			"units": "mg/dL",
			"workflow_state": "verified"
		}
	}`

	req := httptest.NewRequest(http.MethodPost, "/api/v1/reconcile", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	NewReconcileHandler().HandleReconcile(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var out struct {
		HasConflicts           bool `json:"hasConflicts"`
		AllProfileChecksPassed bool `json:"allProfileChecksPassed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.HasConflicts {
		t.Fatal("expected hasConflicts=false")
	}
	if !out.AllProfileChecksPassed {
		t.Fatal("expected allProfileChecksPassed=true")
	}
}
