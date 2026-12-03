package email

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/smithy-go"
)

func TestClassifySendFailure(t *testing.T) {
	cases := []struct {
		name string
		err  error
		kind SendFailureKind
		code string
	}{
		{"explicit throttling", &smithy.GenericAPIError{Code: "TooManyRequestsException"}, SendRetrySafe, "ses_throttled"},
		{"definitive rejection", &smithy.GenericAPIError{Code: "MessageRejected"}, SendDefinitive, "ses_rejected"},
		{"paused account", &smithy.GenericAPIError{Code: "SendingPausedException"}, SendDefinitive, "ses_rejected"},
		{"server failure", &smithy.GenericAPIError{Code: "InternalServiceError"}, SendAcceptanceUnknown, "ses_outcome_unknown"},
		{"timeout", context.DeadlineExceeded, SendAcceptanceUnknown, "ses_outcome_unknown"},
		{"opaque error", errors.New("private provider text"), SendAcceptanceUnknown, "ses_outcome_unknown"},
		{"local preflight", sendFailure(SendRetrySafe, "email_configuration_unavailable"), SendRetrySafe, "email_configuration_unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifySendFailure(tc.err)
			if got.Kind != tc.kind || got.Code != tc.code {
				t.Fatalf("classification = %v/%q, want %v/%q", got.Kind, got.Code, tc.kind, tc.code)
			}
			if got.Error() == tc.err.Error() && tc.name == "opaque error" {
				t.Fatal("provider error escaped the safe classification")
			}
		})
	}
}
