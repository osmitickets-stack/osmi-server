package email

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"html/template"
	"io"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/google/uuid"
	"gopkg.in/gomail.v2"
)

type SESClient struct {
	from    string
	replyTo string
	api     sesEmailAPI
}

type sesEmailAPI interface {
	SendEmail(context.Context, *sesv2.SendEmailInput, ...func(*sesv2.Options)) (*sesv2.SendEmailOutput, error)
}

type TicketEmailItem struct {
	TicketCode     string
	TicketTypeName string
	EventName      string
	EventDate      string
	EventLocation  string
	QRBase64       string
}

type ticketTemplateItem struct {
	TicketCode     string
	TicketTypeName string
	EventName      string
	EventDate      string
	EventLocation  string
	QRCID          string
}

type ticketEmailTemplateData struct {
	CustomerName string
	OrderID      string
	Tickets      []ticketTemplateItem
}

// NewSESAPIClient uses the caller's AWS configuration for SES API delivery.
func NewSESAPIClient(api sesEmailAPI) *SESClient {
	return &SESClient{
		api:     api,
		from:    strings.TrimSpace(os.Getenv("SMTP_FROM")),
		replyTo: strings.TrimSpace(os.Getenv("SMTP_REPLY_TO")),
	}
}

// ValidateConfig lets the worker check its SES API configuration at startup.
func (s *SESClient) ValidateConfig() error {
	if s == nil || s.api == nil {
		return fmt.Errorf("SES API client is not configured")
	}

	var missing []string
	if s.from == "" {
		missing = append(missing, "SMTP_FROM")
	}
	if strings.TrimSpace(os.Getenv("SES_CONFIGURATION_SET")) == "" {
		missing = append(missing, "SES_CONFIGURATION_SET")
	}
	if len(missing) > 0 {
		return fmt.Errorf(
			"email configuration incomplete: missing %s",
			strings.Join(missing, ", "),
		)
	}
	if address, err := mail.ParseAddress(s.from); err != nil || address.Address != s.from {
		return fmt.Errorf("SMTP_FROM must be a bare email address")
	}
	if s.replyTo != "" {
		address, err := mail.ParseAddress(s.replyTo)
		if err != nil || address.Address != s.replyTo {
			return fmt.Errorf("SMTP_REPLY_TO must be a bare email address")
		}
	}

	return nil
}

// SendOrderTicketsEmailWithAttempt tags an outbox attempt so SES feedback can
// be correlated without exposing a customer address or signed QR in a tag.
func (s *SESClient) SendOrderTicketsEmailWithAttempt(
	toEmail string,
	customerName string,
	orderID string,
	tickets []TicketEmailItem,
	attemptID uuid.UUID,
) (string, error) {
	if err := s.ValidateConfig(); err != nil {
		return "", sendFailure(SendRetrySafe, "email_configuration_unavailable")
	}

	toEmail = strings.TrimSpace(toEmail)
	if toEmail == "" {
		return "", sendFailure(SendDefinitive, "invalid_order_data")
	}

	if strings.TrimSpace(customerName) == "" {
		customerName = "Cliente osmi"
	}

	if strings.TrimSpace(orderID) == "" {
		return "", sendFailure(SendDefinitive, "invalid_order_data")
	}

	if len(tickets) == 0 {
		return "", sendFailure(SendDefinitive, "invalid_order_data")
	}

	templateItems := make([]ticketTemplateItem, 0, len(tickets))

	m := gomail.NewMessage()
	m.SetAddressHeader("From", s.from, "OSMI Tickets")
	if s.replyTo != "" {
		m.SetAddressHeader("Reply-To", s.replyTo, "OSMI Tickets")
	}
	m.SetHeader("To", toEmail)
	m.SetHeader("Subject", "Tus boletos están listos - osmi")

	for i, ticket := range tickets {
		if strings.TrimSpace(ticket.TicketCode) == "" {
			return "", sendFailure(SendDefinitive, "invalid_order_data")
		}

		if strings.TrimSpace(ticket.QRBase64) == "" {
			return "", sendFailure(SendDefinitive, "invalid_order_data")
		}

		qrPNG, err := base64.StdEncoding.DecodeString(ticket.QRBase64)
		if err != nil {
			return "", sendFailure(SendDefinitive, "invalid_order_data")
		}

		cid := fmt.Sprintf("ticket-qr-%d", i+1)

		pngData := append([]byte(nil), qrPNG...)

		m.Embed(
			cid+".png",
			gomail.SetHeader(map[string][]string{
				"Content-ID": {
					fmt.Sprintf("<%s>", cid),
				},
			}),
			gomail.SetCopyFunc(func(w io.Writer) error {
				_, err := io.Copy(w, bytes.NewReader(pngData))
				return err
			}),
		)

		templateItems = append(
			templateItems,
			ticketTemplateItem{
				TicketCode:     ticket.TicketCode,
				TicketTypeName: ticket.TicketTypeName,
				EventName:      ticket.EventName,
				EventDate:      ticket.EventDate,
				EventLocation:  ticket.EventLocation,
				QRCID:          cid,
			},
		)
	}

	data := ticketEmailTemplateData{
		CustomerName: customerName,
		OrderID:      orderID,
		Tickets:      templateItems,
	}

	tmpl, err := template.New("ticket-email").Parse(ticketEmailHTML)
	if err != nil {
		return "", sendFailure(SendDefinitive, "email_render_failed")
	}

	var body bytes.Buffer

	if err := tmpl.Execute(&body, data); err != nil {
		return "", sendFailure(SendDefinitive, "email_render_failed")
	}

	var plain strings.Builder
	fmt.Fprintf(&plain, "Hola %s,\n\nTus boletos para el pedido %s están listos.\n", customerName, orderID)
	for _, ticket := range templateItems {
		fmt.Fprintf(&plain, "\n%s — %s\n%s\n%s\nBoleto: %s\n", ticket.EventName, ticket.TicketTypeName, ticket.EventDate, ticket.EventLocation, ticket.TicketCode)
	}
	plain.WriteString("\nPresenta el código QR incluido en la versión HTML de este correo para acceder. Si no puedes verlo, contacta a soporte de OSMI con tu número de pedido.\n")
	m.SetBody("text/plain", plain.String())
	m.AddAlternative("text/html", body.String())
	var raw bytes.Buffer
	if _, err := m.WriteTo(&raw); err != nil {
		return "", sendFailure(SendDefinitive, "email_render_failed")
	}
	input := &sesv2.SendEmailInput{
		FromEmailAddress:     aws.String(s.from),
		Destination:          &types.Destination{ToAddresses: []string{toEmail}},
		Content:              &types.EmailContent{Raw: &types.RawMessage{Data: raw.Bytes()}},
		ConfigurationSetName: aws.String(strings.TrimSpace(os.Getenv("SES_CONFIGURATION_SET"))),
	}
	if s.replyTo != "" {
		input.ReplyToAddresses = []string{s.replyTo}
	}
	if attemptID != uuid.Nil {
		input.EmailTags = []types.MessageTag{{Name: aws.String("osmi_attempt_id"), Value: aws.String(attemptID.String())}}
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

const ticketEmailHTML = `
<!DOCTYPE html>
<html lang="es">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<title>Tus boletos - osmi</title>
</head>

<body style="margin:0;padding:0;background-color:#05010f;font-family:Arial,Helvetica,sans-serif;">
	<table width="100%" cellpadding="0" cellspacing="0" style="background-color:#05010f;padding:40px 20px;">
		<tr>
			<td align="center">

				<table width="100%" cellpadding="0" cellspacing="0" style="max-width:600px;">

					<tr>
						<td style="padding-bottom:30px;text-align:center;">
							<span style="font-size:36px;font-weight:900;color:#ff2bd6;">osmi</span>
							<p style="color:#6f6a7d;font-size:12px;margin-top:4px;text-transform:uppercase;letter-spacing:3px;">
								momentos inolvidables
							</p>
						</td>
					</tr>

					<tr>
						<td style="background:#0c0816;border:1px solid #221a30;border-radius:24px;padding:40px;">

							<span style="display:inline-block;background:#0f2819;border:1px solid #1f5132;color:#22c55e;font-size:11px;font-weight:700;padding:8px 16px;border-radius:99px;text-transform:uppercase;letter-spacing:2px;">
								Compra Confirmada
							</span>

							<h1 style="color:#f0edf6;font-size:28px;font-weight:900;margin:24px 0 8px 0;">
								Gracias, {{.CustomerName}}!
							</h1>

							<p style="color:#a09ab5;font-size:16px;margin:0 0 8px 0;line-height:1.5;">
								Tus boletos están listos.
							</p>

							<p style="color:#6f6a7d;font-size:12px;margin:0 0 32px 0;">
								Orden: {{.OrderID}}
							</p>

							{{range .Tickets}}

							<table width="100%" cellpadding="0" cellspacing="0" style="background:#110c1d;border:1px solid #241a36;border-radius:16px;padding:24px;margin-bottom:24px;">
								<tr>
									<td style="padding-bottom:8px;color:#f0edf6;font-size:18px;font-weight:700;">
										{{.TicketTypeName}}
									</td>
								</tr>

								<tr>
									<td style="padding-bottom:16px;color:#ff2bd6;font-size:15px;font-weight:700;">
										{{.EventName}}
									</td>
								</tr>

								{{if .EventDate}}
								<tr>
									<td style="padding-bottom:8px;color:#a09ab5;font-size:13px;">
										{{.EventDate}}
									</td>
								</tr>
								{{end}}

								{{if .EventLocation}}
								<tr>
									<td style="padding-bottom:16px;color:#a09ab5;font-size:13px;">
										{{.EventLocation}}
									</td>
								</tr>
								{{end}}

								<tr>
									<td align="center" style="padding:20px 0 16px 0;">
										<img
											src="cid:{{.QRCID}}"
											alt="Código QR"
											width="180"
											height="180"
											style="display:block;background:white;padding:12px;border-radius:12px;"
										/>
									</td>
								</tr>

								<tr>
									<td align="center">
										<span style="display:inline-block;background:#251025;border:1px solid #55204f;color:#ff2bd6;font-size:16px;font-weight:900;padding:12px 20px;border-radius:12px;letter-spacing:2px;">
											{{.TicketCode}}
										</span>
									</td>
								</tr>
							</table>

							{{end}}

							<p style="color:#6f6a7d;font-size:12px;text-align:center;margin:24px 0 0 0;">
								Cada código QR corresponde a un boleto individual.
							</p>

							<p style="color:#6f6a7d;font-size:11px;text-align:center;margin:8px 0 0 0;">
								osmi &copy; 2026 · momentos inolvidables
							</p>

						</td>
					</tr>

				</table>

			</td>
		</tr>
	</table>
</body>
</html>
`
