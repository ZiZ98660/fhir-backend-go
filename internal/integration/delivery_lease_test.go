package integration

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"go-fhir-phase1/internal"
)

type stubConnector struct {
	destination string
	deliver     func(ctx context.Context, bundle []byte) (DeliveryResult, error)
}

func (c stubConnector) Destination() string { return c.destination }
func (c stubConnector) Deliver(ctx context.Context, bundle []byte) (DeliveryResult, error) {
	return c.deliver(ctx, bundle)
}

func TestDeliverWithLeaseReleasesTransactionBeforeHTTP(t *testing.T) {
	txOpen := false
	claimCalled := false
	deliverCalled := false
	completeCalled := false
	var completedToken string
	var completedRes DeliveryResult

	claim := func(ctx context.Context) (deliveryClaim, error) {
		claimCalled = true
		txOpen = true
		defer func() { txOpen = false }()
		return deliveryClaim{
			jobID:        "del-1",
			leaseToken:   "lease-abc",
			payload:      []byte(`{"resourceType":"Bundle"}`),
			attemptCount: 1,
			maxAttempts:  3,
		}, nil
	}

	connector := stubConnector{
		destination: "simulated-emr-a",
		deliver: func(ctx context.Context, bundle []byte) (DeliveryResult, error) {
			deliverCalled = true
			if txOpen {
				t.Fatal("database transaction must not remain open during outbound delivery")
			}
			if string(bundle) != `{"resourceType":"Bundle"}` {
				t.Fatalf("unexpected bundle payload: %s", bundle)
			}
			return DeliveryResult{StatusCode: http.StatusOK, ResponseBody: `{"ok":true}`}, nil
		},
	}

	complete := func(ctx context.Context, c deliveryClaim, res DeliveryResult, deliverErr error) (DeliveryResult, error) {
		completeCalled = true
		completedToken = c.leaseToken
		completedRes = res
		if deliverErr != nil {
			t.Fatalf("unexpected delivery error: %v", deliverErr)
		}
		return res, nil
	}

	res, err := deliverWithLease(context.Background(), claim, complete, connector)
	if err != nil {
		t.Fatalf("deliverWithLease failed: %v", err)
	}
	if !claimCalled || !deliverCalled || !completeCalled {
		t.Fatalf("expected all phases to run: claim=%v deliver=%v complete=%v", claimCalled, deliverCalled, completeCalled)
	}
	if completedToken != "lease-abc" {
		t.Fatalf("expected lease token %q, got %q", "lease-abc", completedToken)
	}
	if res.StatusCode != http.StatusOK || completedRes.ResponseBody != `{"ok":true}` {
		t.Fatalf("unexpected delivery result: %+v", res)
	}
}

func TestDeliverWithLeaseIdempotentReplay(t *testing.T) {
	cached := DeliveryResult{StatusCode: http.StatusCreated, ResponseBody: `{"id":"obs-1"}`}
	claim := func(ctx context.Context) (deliveryClaim, error) {
		return deliveryClaim{alreadyDelivered: true, cached: cached}, nil
	}
	connector := stubConnector{
		destination: "simulated-emr-a",
		deliver: func(ctx context.Context, bundle []byte) (DeliveryResult, error) {
			t.Fatal("connector must not be called for an already-delivered job")
			return DeliveryResult{}, nil
		},
	}
	complete := func(ctx context.Context, c deliveryClaim, res DeliveryResult, deliverErr error) (DeliveryResult, error) {
		t.Fatal("complete must not be called for an already-delivered job")
		return DeliveryResult{}, nil
	}

	res, err := deliverWithLease(context.Background(), claim, complete, connector)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res != cached {
		t.Fatalf("expected cached result %+v, got %+v", cached, res)
	}
}

func TestDeliverWithLeaseActiveLeaseConflict(t *testing.T) {
	claim := func(ctx context.Context) (deliveryClaim, error) {
		return deliveryClaim{}, internal.ErrConflict
	}
	connector := stubConnector{
		destination: "simulated-emr-a",
		deliver: func(ctx context.Context, bundle []byte) (DeliveryResult, error) {
			t.Fatal("connector must not be called when lease claim fails")
			return DeliveryResult{}, nil
		},
	}
	complete := func(ctx context.Context, c deliveryClaim, res DeliveryResult, deliverErr error) (DeliveryResult, error) {
		t.Fatal("complete must not be called when lease claim fails")
		return DeliveryResult{}, nil
	}

	if _, err := deliverWithLease(context.Background(), claim, complete, connector); !errors.Is(err, internal.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
}

func TestDeliverWithLeaseRecordsOutcomeAfterCallerCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	recorded := false
	claim := func(ctx context.Context) (deliveryClaim, error) {
		return deliveryClaim{jobID: "del-2", leaseToken: "lease-xyz", payload: []byte(`{}`), attemptCount: 1, maxAttempts: 3}, nil
	}
	connector := stubConnector{
		destination: "simulated-emr-a",
		deliver: func(ctx context.Context, bundle []byte) (DeliveryResult, error) {
			// Simulate the caller disconnecting right as the EMR accepts the request.
			cancel()
			return DeliveryResult{StatusCode: http.StatusOK, ResponseBody: `{"accepted":true}`}, nil
		},
	}
	complete := func(recCtx context.Context, c deliveryClaim, res DeliveryResult, deliverErr error) (DeliveryResult, error) {
		if recCtx.Err() != nil {
			t.Fatalf("expected non-canceled context for completion write, got %v", recCtx.Err())
		}
		recorded = true
		return res, deliverErr
	}

	res, err := deliverWithLease(ctx, claim, complete, connector)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !recorded || res.StatusCode != http.StatusOK {
		t.Fatalf("expected delivery outcome to be recorded, recorded=%v res=%+v", recorded, res)
	}
}

func TestDeliverWithLeaseFencingTokenLost(t *testing.T) {
	claim := func(ctx context.Context) (deliveryClaim, error) {
		return deliveryClaim{jobID: "del-3", leaseToken: "stale-token", payload: []byte(`{}`), attemptCount: 1, maxAttempts: 3}, nil
	}
	connector := stubConnector{
		destination: "simulated-emr-a",
		deliver: func(ctx context.Context, bundle []byte) (DeliveryResult, error) {
			return DeliveryResult{StatusCode: http.StatusOK}, nil
		},
	}
	complete := func(ctx context.Context, c deliveryClaim, res DeliveryResult, deliverErr error) (DeliveryResult, error) {
		return DeliveryResult{}, internal.ErrConflict
	}

	if _, err := deliverWithLease(context.Background(), claim, complete, connector); !errors.Is(err, internal.ErrConflict) {
		t.Fatalf("expected ErrConflict when lease token is lost, got %v", err)
	}
}
