package payment

import (
	"context"
	"errors"
	"testing"

	"github.com/stripe/stripe-go/v83"
)

// refundBackend has no network implementation. The adapter must pass the
// previously persisted amount, PaymentIntent, folio and idempotency key.
type refundBackend struct {
	stripe.Backend
	t     *testing.T
	calls int
	fail  bool
}

func (b *refundBackend) Call(method, path, key string, input stripe.ParamsContainer, output stripe.LastResponseSetter) error {
	b.calls++
	if method == "GET" && path == "/v1/refunds/re_isolated" && key == "sk_test_isolated" {
		r, ok := output.(*stripe.Refund)
		if !ok {
			b.t.Fatal("unexpected refund inspection response target")
		}
		*r = stripe.Refund{ID: "re_isolated", PaymentIntent: &stripe.PaymentIntent{ID: "pi_isolated"},
			Amount: 12500, Currency: stripe.CurrencyMXN, Status: stripe.RefundStatusSucceeded,
			Metadata: map[string]string{"osmi_refund_request": "refund-isolated"}}
		return nil
	}
	if method != "POST" || path != "/v1/refunds" || key != "sk_test_isolated" {
		b.t.Fatalf("unexpected Stripe request: %s %s", method, path)
	}
	p, ok := input.(*stripe.RefundParams)
	if !ok || p.Amount == nil || *p.Amount != 12500 || p.PaymentIntent == nil || *p.PaymentIntent != "pi_isolated" ||
		p.IdempotencyKey == nil || *p.IdempotencyKey != "osmi-ticket-refund-isolated" || p.Metadata["osmi_refund_request"] != "refund-isolated" {
		b.t.Fatal("refund parameters differ from the persisted request")
	}
	if b.fail {
		return errors.New("simulated transport failure")
	}
	r, ok := output.(*stripe.Refund)
	if !ok {
		b.t.Fatal("unexpected Stripe response target")
	}
	*r = stripe.Refund{
		ID: "re_isolated", PaymentIntent: &stripe.PaymentIntent{ID: "pi_isolated"},
		Amount: 12500, Currency: stripe.CurrencyMXN, Status: stripe.RefundStatusPending,
		Metadata: map[string]string{"osmi_refund_request": "refund-isolated"},
	}
	return nil
}

func TestStripeRefundInspectionIsReadOnlyAndChecksIdentity(t *testing.T) {
	previousBackend, previousKey := stripe.GetBackend(stripe.APIBackend), stripe.Key
	b := &refundBackend{t: t}
	stripe.SetBackend(stripe.APIBackend, b)
	t.Cleanup(func() { stripe.SetBackend(stripe.APIBackend, previousBackend); stripe.Key = previousKey })
	client := NewStripeClient("sk_test_isolated")
	result, err := client.RetrieveRefund(context.Background(), "re_isolated")
	if err != nil || result.ID != "re_isolated" || result.PaymentIntentID != "pi_isolated" ||
		result.AmountMinor != 12500 || result.Status != "succeeded" || result.RequestPublicID != "refund-isolated" {
		t.Fatalf("provider inspection mismatch: %+v err=%v", result, err)
	}
	if b.calls != 1 {
		t.Fatalf("expected one GET, got %d calls", b.calls)
	}
	if _, err := client.RetrieveRefund(context.Background(), "invalid"); err == nil || b.calls != 1 {
		t.Fatal("invalid refund identity reached provider")
	}
}

func TestStripeRefundAdapterUsesPersistedIdentityAndNeverCallsNetwork(t *testing.T) {
	previousBackend, previousKey := stripe.GetBackend(stripe.APIBackend), stripe.Key
	b := &refundBackend{t: t}
	stripe.SetBackend(stripe.APIBackend, b)
	t.Cleanup(func() { stripe.SetBackend(stripe.APIBackend, previousBackend); stripe.Key = previousKey })
	client := NewStripeClient("sk_test_isolated")
	for i := 0; i < 2; i++ {
		result, err := client.CreateRefund(context.Background(), "pi_isolated", 12500, "osmi-ticket-refund-isolated", "refund-isolated")
		if err != nil || result.ID != "re_isolated" || result.PaymentIntentID != "pi_isolated" || result.AmountMinor != 12500 || result.Status != "pending" {
			t.Fatalf("unexpected adapter result: %#v, %v", result, err)
		}
	}
	if b.calls != 2 {
		t.Fatalf("expected two calls with the same idempotency key, got %d", b.calls)
	}
	b.fail = true
	if _, err := client.CreateRefund(context.Background(), "pi_isolated", 12500, "osmi-ticket-refund-isolated", "refund-isolated"); err == nil {
		t.Fatal("transport failure was hidden")
	}
	if _, err := client.CreateRefund(context.Background(), "", 12500, "osmi-ticket-refund-isolated", "refund-isolated"); err == nil || b.calls != 3 {
		t.Fatal("invalid refund identity reached provider backend")
	}
}
