package email

import (
	"errors"

	"github.com/aws/smithy-go"
)

// SendFailureKind describes what is known about a SendEmail call. Unknown
// outcomes must never be retried automatically: SES may have accepted them.
type SendFailureKind uint8

const (
	SendRetrySafe SendFailureKind = iota + 1
	SendDefinitive
	SendAcceptanceUnknown
)

type SendFailure struct {
	Kind SendFailureKind
	Code string
}

// Error intentionally excludes the provider response, recipient and ticket.
func (f *SendFailure) Error() string { return f.Code }

func sendFailure(kind SendFailureKind, code string) error {
	return &SendFailure{Kind: kind, Code: code}
}

func classifySendFailure(err error) *SendFailure {
	var failure *SendFailure
	if errors.As(err, &failure) {
		return failure
	}
	// An explicit SES throttling response means the request was rejected.
	// The retry remains bounded by the outbox's per-job attempt limit.
	var apiError smithy.APIError
	if errors.As(err, &apiError) {
		switch apiError.ErrorCode() {
		case "TooManyRequestsException":
			return &SendFailure{Kind: SendRetrySafe, Code: "ses_throttled"}
		case "AccountSuspendedException", "BadRequestException",
			"LimitExceededException", "MailFromDomainNotVerifiedException",
			"MessageRejected", "NotFoundException", "SendingPausedException",
			"AccessDeniedException":
			return &SendFailure{Kind: SendDefinitive, Code: "ses_rejected"}
		}
	}
	// Timeouts, server errors, missing response IDs and unknown errors can
	// follow SES acceptance. Do not infer failure from the SDK return value.
	return &SendFailure{Kind: SendAcceptanceUnknown, Code: "ses_outcome_unknown"}
}
