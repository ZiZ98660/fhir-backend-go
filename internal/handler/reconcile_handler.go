package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"go-fhir-phase1/internal"
	"go-fhir-phase1/internal/reconcile"
)

// ReconcileHandler exposes POST /api/v1/reconcile for testing dual-EMR
// export reconciliation and FHIR profile checks over HTTP/Postman.
type ReconcileHandler struct{}

func NewReconcileHandler() *ReconcileHandler {
	return &ReconcileHandler{}
}

type reconcileRequest struct {
	EMRA reconcile.EMRAExport `json:"emrA"`
	EMRB reconcile.EMRBExport `json:"emrB"`
}

func (h *ReconcileHandler) HandleReconcile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	data, err := readBody(w, r, "application/json")
	if err != nil {
		sendError(w, err)
		return
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var req reconcileRequest
	if err := decoder.Decode(&req); err != nil {
		sendError(w, internal.Invalid("invalid reconciliation request JSON: %v", err))
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		sendError(w, internal.Invalid("exactly one JSON object is required"))
		return
	}

	res, err := reconcile.Reconcile(req.EMRA, req.EMRB)
	if err != nil {
		sendError(w, internal.Invalid("%v", err))
		return
	}
	status := http.StatusOK
	outBundle := &res.Bundle
	if res.HasConflicts {
		status = http.StatusConflict
		outBundle = nil
	}

	checks := reconcile.ValidateFHIRProfile(res.Bundle)
	allPassed := true
	for _, c := range checks {
		if !c.Passed {
			allPassed = false
			break
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		HasConflicts           bool                     `json:"hasConflicts"`
		AllProfileChecksPassed bool                     `json:"allProfileChecksPassed"`
		Discrepancies          []reconcile.Discrepancy  `json:"discrepancies"`
		ProfileChecks          []reconcile.ProfileCheck `json:"profileChecks"`
		Bundle                 *internal.Bundle         `json:"bundle,omitempty"`
	}{
		HasConflicts:           res.HasConflicts,
		AllProfileChecksPassed: allPassed,
		Discrepancies:          res.Discrepancies,
		ProfileChecks:          checks,
		Bundle:                 outBundle,
	})
}
