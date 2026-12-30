package email

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestSESClientValidateSenderAddresses(t *testing.T) {
	t.Setenv("SES_CONFIGURATION_SET", "osmi-transactional-prod")
	tests := []struct {
		name    string
		from    string
		replyTo string
		wantErr bool
	}{
		{name: "verified domain address", from: "boletos@myosmi.com", replyTo: "soporte@example.com"},
		{name: "optional reply to", from: "boletos@myosmi.com"},
		{name: "display name rejected", from: "OSMI <boletos@myosmi.com>", wantErr: true},
		{name: "invalid reply to rejected", from: "boletos@myosmi.com", replyTo: "not-an-address", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SMTP_FROM", tt.from)
			t.Setenv("SMTP_REPLY_TO", tt.replyTo)
			err := NewSESAPIClient(&fakeSESAPI{}).ValidateConfig()
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateConfig() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestSESAPINoTransportFallback(t *testing.T) {
	t.Setenv("SES_CONFIGURATION_SET", "osmi-transactional-prod")
	t.Setenv("SMTP_FROM", "tickets@example.invalid")
	t.Setenv("SMTP_REPLY_TO", "support@example.invalid")
	t.Setenv("SMTP_HOST", "smtp.example.invalid")
	t.Setenv("SMTP_PORT", "1")
	t.Setenv("SMTP_USERNAME", "synthetic")
	t.Setenv("SMTP_PASSWORD", "synthetic")

	sender := NewSESAPIClient(nil)
	if err := sender.ValidateConfig(); err == nil {
		t.Fatal("validation succeeded without an SES API client")
	}
	_, err := sender.SendOrderTicketsEmailWithAttempt("buyer@example.invalid", "Test buyer", "test-order",
		[]TicketEmailItem{{TicketCode: "TEST-1", QRBase64: "iVBORw0KGgo="}}, uuid.New())
	var failure *SendFailure
	if !errors.As(err, &failure) || failure.Kind != SendRetrySafe || failure.Code != "email_configuration_unavailable" {
		t.Fatalf("missing SES client returned unexpected result: %v", err)
	}
}
