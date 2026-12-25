package services

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
)

// EnableBuyerSupportScanner lets the same event-authorized scanner recognize
// scoped credentials from exceptional recovery. Ordinary A5.4 and originals
// retain their existing formats and do not read the support tables.
func (s *TicketService) EnableBuyerSupportScanner() {
	s.buyerSupportScanner = true
}

func (s *TicketService) verifyScannerCredential(credential string) (string, bool, error) {
	if security.IsBuyerSupportCredential(credential) {
		if !s.buyerSupportScanner {
			return "", false, ErrTicketCredentialInvalid
		}
		alias, err := s.ticketCredential.VerifyBuyerSupport(credential)
		return alias, true, err
	}
	ticketID, err := s.ticketCredential.Verify(credential)
	return ticketID, false, err
}

// Lock the case before the existing ticket row lock. This serializes the
// acceptance of the scoped QR and the administrative revocation of its case.
func (s *TicketService) lockBuyerSupportTicket(ctx context.Context, tx pgx.Tx, alias string) (*entities.Ticket, error) {
	var ticketID string
	var fingerprint []byte
	err := tx.QueryRow(ctx, `
		SELECT t.public_uuid::text, b.qr_source_sha256
		FROM billing.buyer_support_tickets b
		JOIN billing.buyer_support_cases c ON c.id=b.case_id
		JOIN billing.guest_recoverable_tickets t ON t.id=b.ticket_id AND t.order_id=c.order_id
		WHERE b.qr_alias=$1 AND c.state='access_issued' AND b.qr_source_sha256 IS NOT NULL
		FOR SHARE OF c`, alias).Scan(&ticketID, &fingerprint)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTicketCredentialInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("inspect buyer support credential: %w", err)
	}

	ticket, err := s.ticketRepo.GetByPublicIDForUpdate(ctx, tx, ticketID)
	if errors.Is(err, repository.ErrTicketNotFound) {
		return nil, ErrTicketCredentialInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("load buyer support ticket: %w", err)
	}
	if ticket == nil || ticket.PublicID != ticketID || ticket.QRCodeData == nil {
		return nil, ErrTicketCredentialInvalid
	}
	current := sha256.Sum256([]byte(*ticket.QRCodeData))
	if subtle.ConstantTimeCompare(fingerprint, current[:]) != 1 {
		return nil, ErrTicketCredentialInvalid
	}
	// The ticket lock may have waited on a transfer or on a refund. Recheck
	// the live ownership view in a new statement after that wait.
	var eligible bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM billing.buyer_support_tickets b
		  JOIN billing.buyer_support_cases c ON c.id=b.case_id
		  JOIN billing.guest_recoverable_tickets t ON t.id=b.ticket_id AND t.order_id=c.order_id
		  WHERE b.qr_alias=$1 AND t.id=$2
		)`, alias, ticket.ID).Scan(&eligible)
	if err != nil {
		return nil, fmt.Errorf("recheck buyer support ticket: %w", err)
	}
	if !eligible {
		return nil, ErrTicketCredentialInvalid
	}
	return ticket, nil
}
