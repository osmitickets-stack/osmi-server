package email

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/google/uuid"
)

// SendRefundNotice uses the same single-attempt SES API client as ticket mail.
// The caller must persist the send window before invoking it. Only an opaque
// attempt ID is attached to SES feedback; the message contains no QR or link.
func (s *SESClient) SendRefundNotice(recipient, subject, body string, attemptID uuid.UUID) (string, error) {
	return s.sendRefundSimple(recipient, subject, body, attemptID)
}

// The refund challenge is generated and stored as a hash before sending. It is
// sent once, never retried blindly after a network error, and carries no QR.
func (s *SESClient) SendRefundGuestChallenge(recipient, code string, attemptID uuid.UUID) (string, error) {
	if len(code) != 43 {
		return "", sendFailure(SendDefinitive, "challenge_content_invalid")
	}
	return s.sendRefundSimple(recipient, "OSMI: acceso temporal a tu devolución",
		fmt.Sprintf("Tu código de acceso temporal es: %s\nCaduca 15 minutos después de solicitarlo. Si no lo solicitaste, ignora este mensaje.", code), attemptID)
}

func (s *SESClient) SendCustomerRegistrationChallenge(recipient, code string, attemptID uuid.UUID) (string, error) {
	if len(code) != 43 {
		return "", sendFailure(SendDefinitive, "challenge_content_invalid")
	}
	return s.sendRefundSimple(recipient, "OSMI: confirma tu correo",
		fmt.Sprintf("Tu código para confirmar el registro es: %s\nExpira en 15 minutos. Si no solicitaste el registro, ignora este mensaje. Si ya tienes cuenta, puedes iniciar sesión normalmente.", code), attemptID)
}

func (s *SESClient) SendGuestPurchaseChallenge(recipient, code string, attemptID uuid.UUID) (string, error) {
	if len(code) != 43 {
		return "", sendFailure(SendDefinitive, "challenge_content_invalid")
	}
	return s.sendRefundSimple(recipient, "OSMI: recupera tus boletos de invitado",
		fmt.Sprintf("Ingresa este código en la página Recuperar boletos de OSMI:\n%s\n\nCaduca 15 minutos después de solicitarlo. Si no lo solicitaste, ignora este mensaje.", code), attemptID)
}

func (s *SESClient) SendBuyerSupportChallenge(recipient, code string, attemptID uuid.UUID) (string, error) {
	if len(code) != 43 {
		return "", sendFailure(SendDefinitive, "challenge_content_invalid")
	}
	return s.sendRefundSimple(recipient, "OSMI: verifica tu correo de atención",
		fmt.Sprintf("Si solicitaste verificar un correo en Ayuda de OSMI, ingresa este código en la pantalla donde abriste tu caso:\n%s\n\nEl código vence en un máximo de 15 minutos. Si no lo solicitaste, ignora este mensaje.", code), attemptID)
}

func (s *SESClient) sendRefundSimple(recipient, subject, body string, attemptID uuid.UUID) (string, error) {
	if s == nil || s.api == nil || s.validateConfig() != nil {
		return "", sendFailure(SendDefinitive, "notice_sender_unavailable")
	}
	if strings.TrimSpace(recipient) == "" || strings.TrimSpace(subject) == "" || strings.TrimSpace(body) == "" || attemptID == uuid.Nil {
		return "", sendFailure(SendDefinitive, "notice_content_invalid")
	}
	input := &sesv2.SendEmailInput{
		FromEmailAddress: aws.String(s.from),
		Destination:      &types.Destination{ToAddresses: []string{recipient}},
		Content: &types.EmailContent{Simple: &types.Message{
			Subject: &types.Content{Data: aws.String(subject), Charset: aws.String("UTF-8")},
			Body:    &types.Body{Text: &types.Content{Data: aws.String(body), Charset: aws.String("UTF-8")}},
		}},
		ConfigurationSetName: aws.String(strings.TrimSpace(os.Getenv("SES_CONFIGURATION_SET"))),
		EmailTags:            []types.MessageTag{{Name: aws.String("osmi_attempt_id"), Value: aws.String(attemptID.String())}},
	}
	if s.replyTo != "" {
		input.ReplyToAddresses = []string{s.replyTo}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, err := s.api.SendEmail(ctx, input)
	if err != nil {
		return "", classifySendFailure(err)
	}
	if result == nil || strings.TrimSpace(aws.ToString(result.MessageId)) == "" {
		return "", sendFailure(SendAcceptanceUnknown, "ses_outcome_unknown")
	}
	return aws.ToString(result.MessageId), nil
}
