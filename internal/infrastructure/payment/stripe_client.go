package payment

import (
	"context"
	"fmt"

	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/stripe/stripe-go/v83"
	"github.com/stripe/stripe-go/v83/paymentintent"
	"github.com/stripe/stripe-go/v83/refund"
)

type StripeClient struct {
	secretKey string
}

// CreateRefund is reachable only through the A5.1.22 feature-gated executor.
// The service persists the key and ticket hold before this network call.
func (c *StripeClient) CreateRefund(ctx context.Context, paymentIntent string, amountMinor int64, idempotencyKey, requestFolio string) (repository.StripeRefund, error) {
	if c == nil || c.secretKey == "" || paymentIntent == "" || amountMinor <= 0 || idempotencyKey == "" || requestFolio == "" {
		return repository.StripeRefund{}, fmt.Errorf("refund provider configuration unavailable")
	}
	params := &stripe.RefundParams{
		Amount: stripe.Int64(amountMinor), PaymentIntent: stripe.String(paymentIntent),
		Metadata: map[string]string{"osmi_refund_request": requestFolio},
	}
	params.Context = ctx
	params.SetIdempotencyKey(idempotencyKey)
	result, err := refund.New(params)
	if err != nil {
		return repository.StripeRefund{}, err
	}
	if result == nil || result.PaymentIntent == nil {
		return repository.StripeRefund{}, fmt.Errorf("refund provider returned incomplete identity")
	}
	return repository.StripeRefund{
		ID: result.ID, PaymentIntentID: result.PaymentIntent.ID,
		RequestPublicID: result.Metadata["osmi_refund_request"],
		AmountMinor:     result.Amount, Currency: string(result.Currency),
		Status: string(result.Status), Reason: string(result.Reason),
	}, nil
}

// RetrieveRefund reads a known provider refund before an authorized manual
// resolution. It never creates or retries a refund.
func (c *StripeClient) RetrieveRefund(ctx context.Context, refundID string) (repository.StripeRefund, error) {
	if c == nil || c.secretKey == "" || len(refundID) < 4 || refundID[:3] != "re_" {
		return repository.StripeRefund{}, fmt.Errorf("refund provider configuration or identity unavailable")
	}
	params := &stripe.RefundParams{}
	params.Context = ctx
	result, err := refund.Get(refundID, params)
	if err != nil {
		return repository.StripeRefund{}, err
	}
	if result == nil || result.ID != refundID || result.PaymentIntent == nil {
		return repository.StripeRefund{}, fmt.Errorf("refund provider returned incomplete identity")
	}
	return repository.StripeRefund{
		ID: result.ID, PaymentIntentID: result.PaymentIntent.ID,
		RequestPublicID: result.Metadata["osmi_refund_request"],
		AmountMinor:     result.Amount, Currency: string(result.Currency),
		Status: string(result.Status), Reason: string(result.Reason),
	}, nil
}

// ListRefundsForPaymentIntent completes Stripe pagination before returning.
// An incomplete provider read must never be interpreted as proof that a
// timed-out refund did not happen. This method performs GET requests only.
func (c *StripeClient) ListRefundsForPaymentIntent(ctx context.Context, paymentIntent string) ([]repository.StripeRefund, error) {
	if c == nil || c.secretKey == "" || len(paymentIntent) < 4 || paymentIntent[:3] != "pi_" {
		return nil, fmt.Errorf("refund provider configuration or payment identity unavailable")
	}
	params := &stripe.RefundListParams{PaymentIntent: stripe.String(paymentIntent)}
	params.Context = ctx
	params.Limit = stripe.Int64(100)
	iterator := refund.List(params)
	results := make([]repository.StripeRefund, 0)
	for iterator.Next() {
		item := iterator.Refund()
		if item == nil || item.ID == "" || item.PaymentIntent == nil || item.PaymentIntent.ID != paymentIntent {
			return nil, fmt.Errorf("refund provider list returned an incomplete or mismatched identity")
		}
		results = append(results, repository.StripeRefund{
			ID: item.ID, PaymentIntentID: item.PaymentIntent.ID,
			RequestPublicID: item.Metadata["osmi_refund_request"],
			AmountMinor:     item.Amount, Currency: string(item.Currency),
			Status: string(item.Status), Reason: string(item.Reason),
		})
		if len(results) > 1000 {
			return nil, fmt.Errorf("refund provider list exceeds reconciliation limit")
		}
	}
	if err := iterator.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func NewStripeClient(secretKey string) *StripeClient {
	stripe.Key = secretKey

	return &StripeClient{
		secretKey: secretKey,
	}
}

func (c *StripeClient) CreatePaymentIntent(
	amount int64,
	currency string,
	orderID string,
	attempt int,
) (*stripe.PaymentIntent, error) {

	params := &stripe.PaymentIntentParams{
		Amount:   stripe.Int64(amount),
		Currency: stripe.String(currency),

		CaptureMethod: stripe.String("automatic"),

		PaymentMethodTypes: stripe.StringSlice([]string{
			"card",
		}),

		Metadata: map[string]string{
			"order_id": orderID,
		},
	}
	params.SetIdempotencyKey(fmt.Sprintf("osmi-pi-%s-%d", orderID, attempt))

	return paymentintent.New(params)
}

func (c *StripeClient) GetPaymentIntent(
	id string,
) (*stripe.PaymentIntent, error) {
	return paymentintent.Get(id, nil)
}

// ReadSupportPayment is provider verification only. It never changes a payment.
func (c *StripeClient) ReadSupportPayment(ctx context.Context, id string) (*stripe.PaymentIntent, error) {
	params := &stripe.PaymentIntentParams{Params: stripe.Params{Context: ctx}}
	params.AddExpand("latest_charge")
	return paymentintent.Get(id, params)
}

func (c *StripeClient) CancelPaymentIntent(id string) (*stripe.PaymentIntent, error) {
	return paymentintent.Cancel(id, &stripe.PaymentIntentCancelParams{
		CancellationReason: stripe.String("abandoned"),
	})
}
