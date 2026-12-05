package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"go-fhir-phase1/internal"
	"go-fhir-phase1/internal/integration"
	"go-fhir-phase1/internal/middleware"
)

type intakeStore struct {
	calls     int
	duplicate bool
	failure   error
	scope     integration.Scope
	bundle    json.RawMessage
}

func (s *intakeStore) Receive(_ context.Context, scope integration.Scope, _ integration.Submission) (integration.Receipt, bool, error) {
	s.calls++
	s.scope = scope
	return integration.Receipt{ID: "msg-test", State: "needs_reconciliation", Reason: "patient-unmatched"}, s.duplicate, s.failure
}
func (s *intakeStore) Get(_ context.Context, scope integration.Scope, id string) (integration.Receipt, error) {
	s.scope = scope
	if id != "msg-test" {
		return integration.Receipt{}, internal.ErrNotFound
	}
	return integration.Receipt{ID: id, State: "needs_reconciliation"}, s.failure
}
func (s *intakeStore) Transform(_ context.Context, scope integration.Scope, id string) (json.RawMessage, error) {
	s.scope = scope
	if s.failure != nil {
		return nil, s.failure
	}
	if id != "msg-test" {
		return nil, internal.ErrNotFound
	}
	return s.bundle, nil
}
func (s *intakeStore) Deliver(context.Context, integration.Scope, string, integration.Connector) (integration.DeliveryResult, error) {
	return integration.DeliveryResult{StatusCode: 200, ResponseBody: `{"status":"ok"}`}, s.failure
}

func TestIntegrationIntakeHTTP(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/integration/synthetic-result.json")
	if err != nil {
		t.Fatal(err)
	}
	store := &intakeStore{}
	scope := integration.Scope{TenantID: "synthetic-demo", SourceID: "synthetic-lis"}
	h := NewIntegrationHandler(integration.NewService(store), scope)
	protected := middleware.AuthMiddleware("test-token", h.HandleResults)
	request := func(method, path, token, media string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		r.Header.Set("Content-Type", media)
		w := httptest.NewRecorder()
		protected(w, r)
		return w
	}
	if w := request("POST", "/api/v1/integration/results", "", "application/json", raw); w.Code != 401 || store.calls != 0 {
		t.Fatal("unauthenticated receipt stored")
	}
	w := request("POST", "/api/v1/integration/results", "test-token", "application/json", raw)
	if w.Code != 202 || w.Header().Get("Location") != "/api/v1/integration/results/msg-test" || store.scope != scope {
		t.Fatalf("intake: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "00001") || strings.Contains(w.Body.String(), "SYN-ORDER") {
		t.Fatal("receipt exposed source identifiers")
	}
	store.duplicate = true
	w = request("POST", "/api/v1/integration/results", "test-token", "application/json", raw)
	var reply struct {
		Duplicate bool `json:"duplicate"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != 200 || !reply.Duplicate {
		t.Fatal("duplicate response incorrect")
	}
	w = request("GET", "/api/v1/integration/results/msg-test", "test-token", "", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatal("status endpoint failed")
	}
	if w := request("GET", "/api/v1/integration/results/missing", "test-token", "", nil); w.Code != 404 {
		t.Fatal("missing receipt not 404")
	}
	if w := request("POST", "/api/v1/integration/results", "test-token", "application/fhir+json", raw); w.Code != 415 {
		t.Fatal("intake confused with FHIR resource API")
	}
	if w := request("POST", "/api/v1/integration/results", "test-token", "application/json", []byte(`null`)); w.Code != 400 {
		t.Fatal("null accepted")
	}
	if w := request("POST", "/api/v1/integration/results", "test-token", "application/json", bytes.Repeat([]byte(" "), maxBodySize+1)); w.Code != 413 {
		t.Fatal("oversized body accepted")
	}
	store.failure = errors.New("secret patient value from database")
	w = request("POST", "/api/v1/integration/results", "test-token", "application/json", raw)
	if w.Code != 500 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal("storage details leaked")
	}

	// /$transform endpoint tests
	store.failure = nil
	store.bundle = json.RawMessage(`{"resourceType":"Bundle","type":"transaction"}`)
	if w := request("GET", "/api/v1/integration/results/msg-test/$transform", "test-token", "", nil); w.Code != 405 {
		t.Fatalf("expected 405 on GET $transform, got %d", w.Code)
	}
	if w := request("POST", "/api/v1/integration/results/$transform", "test-token", "", nil); w.Code != 404 {
		t.Fatalf("expected 404 on missing receipt id for $transform, got %d", w.Code)
	}
	if w := request("POST", "/api/v1/integration/results/msg-test/$transform", "test-token", "application/json", []byte(`{"unexpected":true}`)); w.Code != 400 {
		t.Fatalf("expected 400 when body supplied to $transform, got %d", w.Code)
	}
	w = request("POST", "/api/v1/integration/results/msg-test/$transform", "test-token", "", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/fhir+json" || !strings.Contains(w.Body.String(), `"type":"transaction"`) {
		t.Fatalf("expected 200 FHIR Bundle on $transform, got %d %s", w.Code, w.Body.String())
	}
	if w := request("POST", "/api/v1/integration/results/missing/$transform", "test-token", "", nil); w.Code != 404 {
		t.Fatalf("expected 404 on missing receipt $transform, got %d", w.Code)
	}
	store.failure = internal.ErrConflict
	if w := request("POST", "/api/v1/integration/results/msg-test/$transform", "test-token", "", nil); w.Code != 409 {
		t.Fatalf("expected 409 on $transform conflict, got %d", w.Code)
	}
	store.failure = errors.New("secret patient value from database")
	w = request("POST", "/api/v1/integration/results/msg-test/$transform", "test-token", "", nil)
	if w.Code != 500 || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("$transform leaked storage details: %d %s", w.Code, w.Body.String())
	}

	// Test deliver endpoint
	store.failure = nil
	svc := integration.NewService(store)
	svc.RegisterConnector(integration.NewHTTPConnector("simulated-emr-a", "http://example.com", "", nil))
	hDeliver := NewIntegrationHandler(svc, scope)
	protectedDeliver := middleware.AuthMiddleware("test-token", hDeliver.HandleResults)
	rDeliver := httptest.NewRequest("POST", "/api/v1/integration/results/msg-test/$deliver", nil)
	rDeliver.Header.Set("Authorization", "Bearer test-token")
	wDeliver := httptest.NewRecorder()
	protectedDeliver(wDeliver, rDeliver)
	if wDeliver.Code != 200 {
		t.Fatalf("deliver endpoint failed with status %d: %s", wDeliver.Code, wDeliver.Body.String())
	}
}
