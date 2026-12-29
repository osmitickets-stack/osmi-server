// internal/infrastructure/repositories/postgres/ticket_repository.go

package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/enums"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

// TicketRepository implementa la interfaz repository.TicketRepository usando PostgreSQL
type TicketRepository struct {
	db *pgxpool.Pool
}

// NewTicketRepository crea una nueva instancia del repositorio

func NewTicketRepository(db *pgxpool.Pool) *TicketRepository {
	return &TicketRepository{
		db: db,
	}
}

// handleError mapea errores de PostgreSQL a nuestros errores de dominio
func (r *TicketRepository) handleError(err error, context string) error {
	if err == nil {
		return nil
	}

	// Errores específicos de PostgreSQL
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.ErrTicketNotFound
	}

	// Verificar si es un error de PostgreSQL con código
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // Unique violation
			if strings.Contains(pgErr.ConstraintName, "tickets_code_key") {
				return repository.ErrTicketDuplicateCode
			}

			if strings.Contains(pgErr.ConstraintName, "tickets_public_uuid_key") {
				return repository.ErrTicketAlreadyExists
			}
		case "23503": // Foreign key violation
			return fmt.Errorf("referenced record not found: %w", err)
		}
	}
	return fmt.Errorf("%s: %w", context, err)
}

// Find busca tickets según los criterios del filtro (CON JOINS)
func (r *TicketRepository) Find(ctx context.Context, filter *repository.TicketFilter) ([]*entities.Ticket, int64, error) {
	const buyerHistory = `t.status IN ('sold','checked_in','cancelled','refunded') AND EXISTS (
	    SELECT 1 FROM billing.orders history_order WHERE history_order.id = t.order_id
	      AND history_order.payment_status IN ('paid','partially_refunded','refunded'))`
	baseQuery := `
    SELECT 
        t.id, t.public_uuid, t.ticket_type_id, t.event_id, t.customer_id, t.order_id,
        t.code, t.secret_hash, t.qr_code_data, t.status, t.final_price, t.currency, t.tax_amount,
        t.attendee_name, t.attendee_email, t.attendee_phone,
        t.checked_in_at, t.checked_in_by, t.checkin_method, t.checkin_location,
        t.reserved_at, t.reserved_by, t.reservation_expires_at,
        t.transfer_token, t.transferred_from, t.transferred_at,
        t.validation_count, t.last_validated_at,
        t.sold_at, t.cancelled_at, t.refunded_at,
        t.created_at, t.updated_at,
        COALESCE(e.name, '') as event_name,
        COALESCE(e.venue_name, '') as location,
        COALESCE(c.name, '') as category_name,
        COALESCE(tt.name, ''), e.starts_at, COALESCE(e.timezone, ''),
        COALESCE(holder.full_name, ''), COALESCE((` + buyerHistory + `), false),
        EXISTS(SELECT 1 FROM billing.refund_ticket_holds h WHERE h.ticket_id = t.id),
        COALESCE(o.payment_status, '')
    FROM ticketing.tickets t
    LEFT JOIN ticketing.events e ON t.event_id = e.id
    LEFT JOIN ticketing.ticket_types tt ON t.ticket_type_id = tt.id
    LEFT JOIN ticketing.categories c ON c.id = e.primary_category_id
    LEFT JOIN crm.customers holder ON holder.id = t.customer_id
    LEFT JOIN billing.orders o ON o.id = t.order_id
    WHERE 1=1

`
	countQuery := `SELECT COUNT(*) FROM ticketing.tickets t WHERE 1=1`
	var conditions []string
	args := pgx.NamedArgs{}
	argPos := 1

	// Aplicar filtros
	if filter != nil {
		if filter.PaidHistoryOnly {
			conditions = append(conditions, buyerHistory)
		}
		// Filtro por IDs
		if len(filter.IDs) > 0 {
			conditions = append(conditions, fmt.Sprintf("t.id = ANY(@id_%d)", argPos))
			args[fmt.Sprintf("id_%d", argPos)] = filter.IDs
			argPos++
		}

		// Filtro por PublicIDs
		if len(filter.PublicIDs) > 0 {
			conditions = append(conditions, fmt.Sprintf("t.public_uuid = ANY(@public_%d)", argPos))
			args[fmt.Sprintf("public_%d", argPos)] = filter.PublicIDs
			argPos++
		}

		// Filtro por EventID
		if filter.EventID != nil {
			conditions = append(conditions, fmt.Sprintf("t.event_id = @event_%d", argPos))
			args[fmt.Sprintf("event_%d", argPos)] = *filter.EventID
			argPos++
		}

		// Filtro por TicketTypeID
		if filter.TicketTypeID != nil {
			conditions = append(conditions, fmt.Sprintf("t.ticket_type_id = @type_%d", argPos))
			args[fmt.Sprintf("type_%d", argPos)] = *filter.TicketTypeID
			argPos++
		}

		// Filtro por CustomerID
		if filter.CustomerID != nil {
			conditions = append(conditions, fmt.Sprintf("t.customer_id = @customer_%d", argPos))
			args[fmt.Sprintf("customer_%d", argPos)] = *filter.CustomerID
			argPos++
		}

		// Filtro por OrderID
		if filter.OrderID != nil {
			conditions = append(conditions, fmt.Sprintf("t.order_id = @order_%d", argPos))
			args[fmt.Sprintf("order_%d", argPos)] = *filter.OrderID
			argPos++
		}

		// Filtro por Code
		if filter.Code != nil {
			conditions = append(conditions, fmt.Sprintf("t.code = @code_%d", argPos))
			args[fmt.Sprintf("code_%d", argPos)] = *filter.Code
			argPos++
		}

		// Filtro por Status (múltiples estados)
		if len(filter.Status) > 0 {
			statusStrings := make([]string, len(filter.Status))
			for i, s := range filter.Status {
				statusStrings[i] = string(s)
			}
			conditions = append(conditions, fmt.Sprintf("t.status = ANY(@status_%d)", argPos))
			args[fmt.Sprintf("status_%d", argPos)] = statusStrings
			argPos++
		}

		// Filtro por TransferToken
		if filter.TransferToken != nil {
			conditions = append(conditions, fmt.Sprintf("t.transfer_token = @token_%d", argPos))
			args[fmt.Sprintf("token_%d", argPos)] = *filter.TransferToken
			argPos++
		}

		// Filtros por fechas
		if filter.CreatedFrom != nil {
			conditions = append(conditions, fmt.Sprintf("t.created_at >= @created_from_%d", argPos))
			args[fmt.Sprintf("created_from_%d", argPos)] = *filter.CreatedFrom
			argPos++
		}

		if filter.CreatedTo != nil {
			conditions = append(conditions, fmt.Sprintf("t.created_at <= @created_to_%d", argPos))
			args[fmt.Sprintf("created_to_%d", argPos)] = *filter.CreatedTo
			argPos++
		}

		if filter.SoldFrom != nil {
			conditions = append(conditions, fmt.Sprintf("t.sold_at >= @sold_from_%d", argPos))
			args[fmt.Sprintf("sold_from_%d", argPos)] = *filter.SoldFrom
			argPos++
		}

		if filter.SoldTo != nil {
			conditions = append(conditions, fmt.Sprintf("t.sold_at <= @sold_to_%d", argPos))
			args[fmt.Sprintf("sold_to_%d", argPos)] = *filter.SoldTo
			argPos++
		}

		if filter.CheckedInFrom != nil {
			conditions = append(conditions, fmt.Sprintf("t.checked_in_at >= @checked_from_%d", argPos))
			args[fmt.Sprintf("checked_from_%d", argPos)] = *filter.CheckedInFrom
			argPos++
		}
		if filter.CheckedInTo != nil {
			conditions = append(conditions, fmt.Sprintf("t.checked_in_at <= @checked_to_%d", argPos))
			args[fmt.Sprintf("checked_to_%d", argPos)] = *filter.CheckedInTo
			argPos++
		}

		// Filtros booleanos
		if filter.HasCheckedIn != nil {
			if *filter.HasCheckedIn {
				conditions = append(conditions, "t.checked_in_at IS NOT NULL")
			} else {
				conditions = append(conditions, "t.checked_in_at IS NULL")
			}
		}
		if filter.HasReservation != nil {
			if *filter.HasReservation {
				conditions = append(conditions, "t.reserved_at IS NOT NULL")
			} else {
				conditions = append(conditions, "t.reserved_at IS NULL")
			}
		}
	}

	// Unir condiciones
	if len(conditions) > 0 {
		whereClause := " AND " + strings.Join(conditions, " AND ")
		baseQuery += whereClause
		countQuery += whereClause
	}

	// Obtener total
	var total int64
	err := r.db.QueryRow(ctx, countQuery, args).Scan(&total)
	if err != nil {
		return nil, 0, r.handleError(err, "failed to count tickets")
	}

	// Añadir ordenamiento y paginación
	if filter != nil {
		// Ordenamiento
		sortBy := "created_at"
		sortOrder := "DESC"
		if filter.SortBy != "" {
			allowedSortColumns := map[string]bool{
				"created_at":    true,
				"sold_at":       true,
				"checked_in_at": true,
				"final_price":   true,
				"status":        true,
			}

			if allowedSortColumns[filter.SortBy] {
				sortBy = filter.SortBy
			}
		}

		if filter.SortOrder != "" {
			if strings.ToUpper(filter.SortOrder) == "ASC" {
				sortOrder = "ASC"
			}
		}

		baseQuery += fmt.Sprintf(" ORDER BY t.%s %s, t.id %s", sortBy, sortOrder, sortOrder)

		// Paginación
		if filter.Limit > 0 {
			baseQuery += fmt.Sprintf(" LIMIT @limit")
			args["limit"] = filter.Limit
		}

		if filter.Offset > 0 {
			baseQuery += fmt.Sprintf(" OFFSET @offset")
			args["offset"] = filter.Offset
		}
	} else {
		baseQuery += " ORDER BY t.created_at DESC, t.id DESC LIMIT 20"
	}

	// Ejecutar query
	rows, err := r.db.Query(ctx, baseQuery, args)
	if err != nil {
		return nil, 0, r.handleError(err, "failed to find tickets")
	}

	defer rows.Close()
	var tickets []*entities.Ticket

	for rows.Next() {
		var ticket entities.Ticket
		var attendeeName, attendeeEmail, attendeePhone, qrCodeData *string
		var checkedInBy, reservedBy *int64
		var checkinMethod, checkinLocation *string
		var checkedInAt, reservedAt, reservationExpiresAt, soldAt, cancelledAt, refundedAt, lastValidatedAt *time.Time
		var transferredFrom *int64
		var transferToken *string

		err = rows.Scan(
			&ticket.ID, &ticket.PublicID, &ticket.TicketTypeID, &ticket.EventID, &ticket.CustomerID, &ticket.OrderID,
			&ticket.Code, &ticket.SecretHash, &qrCodeData, &ticket.Status, &ticket.FinalPrice, &ticket.Currency, &ticket.TaxAmount,
			&attendeeName, &attendeeEmail, &attendeePhone,
			&checkedInAt, &checkedInBy, &checkinMethod, &checkinLocation,
			&reservedAt, &reservedBy, &reservationExpiresAt,
			&transferToken, &transferredFrom, &ticket.TransferredAt,
			&ticket.ValidationCount, &lastValidatedAt,
			&soldAt, &cancelledAt, &refundedAt,
			&ticket.CreatedAt, &ticket.UpdatedAt,
			&ticket.EventName, &ticket.Location, &ticket.CategoryName,
			&ticket.TicketTypeName, &ticket.EventStartsAt, &ticket.EventTimezone,
			&ticket.HolderName, &ticket.PaidHistory, &ticket.RefundHeld, &ticket.OrderPaymentStatus,
		)
		if err != nil {
			return nil, 0, r.handleError(err, "failed to scan ticket row")
		}

		// Asignar campos NULL
		ticket.AttendeeName = attendeeName
		ticket.AttendeeEmail = attendeeEmail
		ticket.AttendeePhone = attendeePhone
		ticket.QRCodeData = qrCodeData
		ticket.CheckedInAt = checkedInAt
		ticket.CheckedInBy = checkedInBy
		ticket.CheckinMethod = checkinMethod
		ticket.CheckinLocation = checkinLocation
		ticket.ReservedAt = reservedAt
		ticket.ReservedBy = reservedBy
		ticket.ReservationExpiresAt = reservationExpiresAt
		ticket.TransferToken = transferToken
		ticket.TransferredFrom = transferredFrom
		ticket.LastValidatedAt = lastValidatedAt
		ticket.SoldAt = soldAt
		ticket.CancelledAt = cancelledAt
		ticket.RefundedAt = refundedAt
		tickets = append(tickets, &ticket)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, r.handleError(err, "failed to read tickets")
	}

	return tickets, total, nil
}

// GetByID obtiene un ticket por su ID numérico
func (r *TicketRepository) GetByID(ctx context.Context, id int64) (*entities.Ticket, error) {
	filter := &repository.TicketFilter{
		IDs:   []int64{id},
		Limit: 1,
	}

	tickets, _, err := r.Find(ctx, filter)

	if err != nil {
		return nil, err
	}

	if len(tickets) == 0 {
		return nil, repository.ErrTicketNotFound
	}

	return tickets[0], nil
}

// GetByPublicID obtiene un ticket por su UUID público
func (r *TicketRepository) GetByPublicID(ctx context.Context, publicID string) (*entities.Ticket, error) {
	filter := &repository.TicketFilter{
		PublicIDs: []string{publicID},
		Limit:     1,
	}

	tickets, _, err := r.Find(ctx, filter)

	if err != nil {
		return nil, err
	}

	if len(tickets) == 0 {
		return nil, repository.ErrTicketNotFound
	}
	return tickets[0], nil
}

// GetByCode obtiene un ticket por su código único
func (r *TicketRepository) GetByCode(ctx context.Context, code string) (*entities.Ticket, error) {
	filter := &repository.TicketFilter{
		Code:  &code,
		Limit: 1,
	}

	tickets, _, err := r.Find(ctx, filter)
	if err != nil {
		return nil, err
	}

	if len(tickets) == 0 {
		return nil, repository.ErrTicketNotFound
	}
	return tickets[0], nil
}

// Create inserta un nuevo ticket
func (r *TicketRepository) Create(ctx context.Context, ticket *entities.Ticket) error {
	// Validar el ticket
	if err := ticket.Validate(); err != nil {
		return err
	}

	query := `
        INSERT INTO ticketing.tickets (
            public_uuid, ticket_type_id, event_id, customer_id, order_id,
            code, secret_hash, qr_code_data, status, final_price, currency, tax_amount,
            attendee_name, attendee_email, attendee_phone,
            checked_in_at, checked_in_by, checkin_method, checkin_location,
            reserved_at, reserved_by, reservation_expires_at,
            transfer_token, transferred_from, transferred_at,
            validation_count, last_validated_at,
            sold_at, cancelled_at, refunded_at,
            created_at, updated_at

        ) VALUES (
            gen_random_uuid(), $1, $2, $3, $4,
            $5, $6, $7, $8, $9, $10, $11,
            $12, $13, $14, $15, $16, $17, $18,
            $19, $20, $21, $22, $23, $24,
            $25, $26, $27, $28, $29,
            NOW(), NOW()
        )
        RETURNING id, public_uuid, created_at, updated_at
    `

	err := r.db.QueryRow(ctx, query,
		ticket.TicketTypeID, ticket.EventID, ticket.CustomerID, ticket.OrderID,
		ticket.Code, ticket.SecretHash, ticket.QRCodeData, ticket.Status,
		ticket.FinalPrice, ticket.Currency, ticket.TaxAmount,
		ticket.AttendeeName, ticket.AttendeeEmail, ticket.AttendeePhone,
		ticket.CheckedInAt, ticket.CheckedInBy, ticket.CheckinMethod, ticket.CheckinLocation,
		ticket.ReservedAt, ticket.ReservedBy, ticket.ReservationExpiresAt,
		ticket.TransferToken, ticket.TransferredFrom, ticket.TransferredAt,
		ticket.ValidationCount, ticket.LastValidatedAt,
		ticket.SoldAt, ticket.CancelledAt, ticket.RefundedAt,
	).Scan(&ticket.ID, &ticket.PublicID, &ticket.CreatedAt, &ticket.UpdatedAt)
	if err != nil {
		return r.handleError(err, "failed to create ticket")
	}

	return nil
}

// CreateBatch crea múltiples tickets en una transacción
func (r *TicketRepository) CreateBatch(ctx context.Context, tickets []*entities.Ticket) error {
	if len(tickets) == 0 {
		return nil
	}

	// Iniciar transacción
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return r.handleError(err, "failed to begin transaction")
	}

	defer tx.Rollback(ctx)

	query := `
        INSERT INTO ticketing.tickets (
            public_uuid, ticket_type_id, event_id, customer_id, order_id,
            code, secret_hash, qr_code_data, status, final_price, currency, tax_amount,
            attendee_name, attendee_email, attendee_phone,
            checked_in_at, checked_in_by, checkin_method, checkin_location,
            reserved_at, reserved_by, reservation_expires_at,
            transfer_token, transferred_from, transferred_at,
            validation_count, last_validated_at,
            sold_at, cancelled_at, refunded_at,
            created_at, updated_at

        ) VALUES (
            gen_random_uuid(), $1, $2, $3, $4,
            $5, $6, $7, $8, $9, $10, $11,
            $12, $13, $14, $15, $16, $17, $18,
            $19, $20, $21, $22, $23, $24,
            $25, $26, $27, $28, $29,
            NOW(), NOW()
        )
    `

	for _, ticket := range tickets {
		if err := ticket.Validate(); err != nil {
			return err
		}

		_, err = tx.Exec(ctx, query,
			ticket.TicketTypeID, ticket.EventID, ticket.CustomerID, ticket.OrderID,
			ticket.Code, ticket.SecretHash, ticket.QRCodeData, ticket.Status,
			ticket.FinalPrice, ticket.Currency, ticket.TaxAmount,
			ticket.AttendeeName, ticket.AttendeeEmail, ticket.AttendeePhone,
			ticket.CheckedInAt, ticket.CheckedInBy, ticket.CheckinMethod, ticket.CheckinLocation,
			ticket.ReservedAt, ticket.ReservedBy, ticket.ReservationExpiresAt,
			ticket.TransferToken, ticket.TransferredFrom, ticket.TransferredAt,
			ticket.ValidationCount, ticket.LastValidatedAt,
			ticket.SoldAt, ticket.CancelledAt, ticket.RefundedAt,
		)

		if err != nil {
			return r.handleError(err, "failed to create ticket in batch")
		}
	}

	return tx.Commit(ctx)
}

// Update actualiza un ticket existente
func (r *TicketRepository) Update(ctx context.Context, ticket *entities.Ticket) error {
	query := `
        UPDATE ticketing.tickets SET
            ticket_type_id = $1,
            event_id = $2,
            customer_id = $3,
            order_id = $4,
            qr_code_data = $5,
            status = $6,
            final_price = $7,
            currency = $8,
            tax_amount = $9,
            attendee_name = $10,
            attendee_email = $11,
            attendee_phone = $12,
            checked_in_at = $13,
            checked_in_by = $14,
            checkin_method = $15,
            checkin_location = $16,
            reserved_at = $17,
            reserved_by = $18,
            reservation_expires_at = $19,
            transfer_token = $20,
            transferred_from = $21,
            transferred_at = $22,
            validation_count = $23,
            last_validated_at = $24,
            sold_at = $25,
            cancelled_at = $26,
            refunded_at = $27,
            updated_at = NOW()
        WHERE id = $28
        RETURNING updated_at
    `
	err := r.db.QueryRow(ctx, query,
		ticket.TicketTypeID, ticket.EventID, ticket.CustomerID, ticket.OrderID,
		ticket.QRCodeData, ticket.Status, ticket.FinalPrice, ticket.Currency, ticket.TaxAmount,
		ticket.AttendeeName, ticket.AttendeeEmail, ticket.AttendeePhone,
		ticket.CheckedInAt, ticket.CheckedInBy, ticket.CheckinMethod, ticket.CheckinLocation,
		ticket.ReservedAt, ticket.ReservedBy, ticket.ReservationExpiresAt,
		ticket.TransferToken, ticket.TransferredFrom, ticket.TransferredAt,
		ticket.ValidationCount, ticket.LastValidatedAt,
		ticket.SoldAt, ticket.CancelledAt, ticket.RefundedAt,
		ticket.ID,
	).Scan(&ticket.UpdatedAt)

	if err != nil {
		return r.handleError(err, "failed to update ticket")
	}

	return nil
}

// Delete elimina un ticket (usar con precaución, mejor usar Cancel)
func (r *TicketRepository) Delete(ctx context.Context, id int64) error {
	cmdTag, err := r.db.Exec(ctx, `DELETE FROM ticketing.tickets WHERE id = $1`, id)
	if err != nil {
		return r.handleError(err, "failed to delete ticket")
	}

	if cmdTag.RowsAffected() == 0 {
		return repository.ErrTicketNotFound
	}
	return nil
}

// Exists verifica si existe un ticket con el ID dado
func (r *TicketRepository) Exists(ctx context.Context, id int64) (bool, error) {
	var exists bool
	query := `SELECT EXISTS(SELECT 1 FROM ticketing.tickets WHERE id = $1)`
	err := r.db.QueryRow(ctx, query, id).Scan(&exists)
	if err != nil {
		return false, r.handleError(err, "failed to check ticket existence")
	}
	return exists, nil
}

// ExistsByCode verifica si existe un ticket con el código dado
func (r *TicketRepository) ExistsByCode(ctx context.Context, code string) (bool, error) {
	var exists bool
	query := `SELECT EXISTS(SELECT 1 FROM ticketing.tickets WHERE code = $1)`
	err := r.db.QueryRow(ctx, query, code).Scan(&exists)

	if err != nil {
		return false, r.handleError(err, "failed to check ticket code existence")
	}

	return exists, nil
}

// UpdateStatus actualiza el estado de un ticket
func (r *TicketRepository) UpdateStatus(ctx context.Context, ticketID int64, status enums.TicketStatus) error {
	// Verificar transición válida
	var currentStatus string
	err := r.db.QueryRow(ctx, `SELECT status FROM ticketing.tickets WHERE id = $1`, ticketID).Scan(&currentStatus)

	if err != nil {
		return r.handleError(err, "failed to get current status")
	}

	if !enums.CanTransitionTicket(enums.TicketStatus(currentStatus), status) {
		return repository.ErrInvalidTicketStatus
	}

	query := `
        UPDATE ticketing.tickets 
        SET status = $1, updated_at = NOW() 
        WHERE id = $2
    `
	cmdTag, err := r.db.Exec(ctx, query, string(status), ticketID)

	if err != nil {
		return r.handleError(err, "failed to update ticket status")
	}

	if cmdTag.RowsAffected() == 0 {
		return repository.ErrTicketNotFound
	}
	return nil
}

// Reserve reserva un ticket
func (r *TicketRepository) Reserve(ctx context.Context, ticketID int64, reservedBy int64, expiresAt time.Time) error {
	now := time.Now()
	query := `
        UPDATE ticketing.tickets 
        SET status = 'reserved', 
            reserved_at = $1, 
            reserved_by = $2, 
            reservation_expires_at = $3,
            updated_at = $1
        WHERE id = $4 AND status = 'available'
    `
	cmdTag, err := r.db.Exec(ctx, query, now, reservedBy, expiresAt, ticketID)

	if err != nil {
		return r.handleError(err, "failed to reserve ticket")
	}

	if cmdTag.RowsAffected() == 0 {
		return repository.ErrTicketNotAvailable
	}

	return nil
}

// ReleaseReservation libera una reserva
func (r *TicketRepository) ReleaseReservation(ctx context.Context, ticketID int64) error {
	query := `
        UPDATE ticketing.tickets 
        SET status = 'available', 
            reserved_at = NULL, 
            reserved_by = NULL, 
            reservation_expires_at = NULL,
            updated_at = NOW()
        WHERE id = $1 AND status = 'reserved'
    `
	cmdTag, err := r.db.Exec(ctx, query, ticketID)

	if err != nil {
		return r.handleError(err, "failed to release reservation")
	}

	if cmdTag.RowsAffected() == 0 {
		return repository.ErrTicketNotAvailable
	}
	return nil
}

// Transfer transfiere un ticket a otro cliente
func (r *TicketRepository) Transfer(ctx context.Context, ticketID int64, ownerCustomerID int64, toCustomerID int64, transferToken string, newCredential string) error {
	query := `
        UPDATE ticketing.tickets 
        SET customer_id = $1, 
            transferred_from = $2, 
            transferred_at = NOW(),
            transfer_token = $3,
            qr_code_data = $5,
            status = 'sold',
            updated_at = NOW()
        WHERE id = $4 AND customer_id = $2 AND status = 'sold'
          AND NOT EXISTS (SELECT 1 FROM billing.refund_ticket_holds h WHERE h.ticket_id=ticketing.tickets.id)
    `
	cmdTag, err := r.db.Exec(ctx, query, toCustomerID, ownerCustomerID, transferToken, ticketID, newCredential)

	if err != nil {
		return r.handleError(err, "failed to transfer ticket")
	}

	if cmdTag.RowsAffected() == 0 {
		return repository.ErrTicketNotAvailable
	}
	return nil
}

// Cancel cancela un ticket
func (r *TicketRepository) Cancel(ctx context.Context, ticketID int64) error {
	now := time.Now()
	query := `
        UPDATE ticketing.tickets 
        SET status = 'cancelled', 
            cancelled_at = $1,
            updated_at = $1
        WHERE id = $2 AND status IN ('available', 'reserved', 'sold')
    `
	cmdTag, err := r.db.Exec(ctx, query, now, ticketID)

	if err != nil {
		return r.handleError(err, "failed to cancel ticket")
	}

	if cmdTag.RowsAffected() == 0 {
		return repository.ErrTicketNotAvailable
	}
	return nil
}

// Refund reembolsa un ticket
func (r *TicketRepository) Refund(ctx context.Context, ticketID int64) error {
	now := time.Now()
	query := `
        UPDATE ticketing.tickets 
        SET status = 'refunded', 
            refunded_at = $1,
            updated_at = $1
        WHERE id = $2 AND status = 'sold'
    `
	cmdTag, err := r.db.Exec(ctx, query, now, ticketID)
	if err != nil {
		return r.handleError(err, "failed to refund ticket")
	}

	if cmdTag.RowsAffected() == 0 {
		return repository.ErrTicketNotAvailable
	}

	return nil
}

// ValidateTicket valida un ticket por código y hash secreto
func (r *TicketRepository) IsRefundHeld(ctx context.Context, ticketID int64) (bool, error) {
	var held bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM billing.refund_ticket_holds WHERE ticket_id=$1)`, ticketID).Scan(&held)
	return held, err
}

// ValidateTicket valida un ticket por código y hash secreto
func (r *TicketRepository) ValidateTicket(ctx context.Context, code, secretHash string) (*entities.Ticket, error) {
	query := `
        SELECT 
            id, public_uuid, ticket_type_id, event_id, customer_id, order_id,
            code, secret_hash, qr_code_data, status, final_price, currency, tax_amount,
            attendee_name, attendee_email, attendee_phone,
            checked_in_at, checked_in_by, checkin_method, checkin_location,
            reserved_at, reserved_by, reservation_expires_at,
            transfer_token, transferred_from, transferred_at,
            validation_count, last_validated_at,
            sold_at, cancelled_at, refunded_at,
            created_at, updated_at
        FROM ticketing.tickets
        WHERE code = $1 AND secret_hash = $2
    `
	var ticket entities.Ticket

	err := r.db.QueryRow(ctx, query, code, secretHash).Scan(
		&ticket.ID, &ticket.PublicID, &ticket.TicketTypeID, &ticket.EventID, &ticket.CustomerID, &ticket.OrderID,
		&ticket.Code, &ticket.SecretHash, &ticket.QRCodeData, &ticket.Status, &ticket.FinalPrice, &ticket.Currency, &ticket.TaxAmount,
		&ticket.AttendeeName, &ticket.AttendeeEmail, &ticket.AttendeePhone,
		&ticket.CheckedInAt, &ticket.CheckedInBy, &ticket.CheckinMethod, &ticket.CheckinLocation,
		&ticket.ReservedAt, &ticket.ReservedBy, &ticket.ReservationExpiresAt,
		&ticket.TransferToken, &ticket.TransferredFrom, &ticket.TransferredAt,
		&ticket.ValidationCount, &ticket.LastValidatedAt,
		&ticket.SoldAt, &ticket.CancelledAt, &ticket.RefundedAt,
		&ticket.CreatedAt, &ticket.UpdatedAt,
	)

	if err != nil {
		return nil, r.handleError(err, "failed to validate ticket")
	}

	return &ticket, nil
}

// GetEventStats obtiene estadísticas de tickets para un evento (por public_uuid)

func (r *TicketRepository) GetEventStats(ctx context.Context, eventPublicID string) (*repository.TicketStats, error) {
	// Primero obtener el ID numérico del evento
	var eventID int64
	err := r.db.QueryRow(ctx, `SELECT id FROM ticketing.events WHERE public_uuid = $1`, eventPublicID).Scan(&eventID)
	if err != nil {
		return nil, r.handleError(err, "failed to find event")
	}

	query := `
        SELECT 
            COUNT(*) as total_tickets,
            COUNT(CASE WHEN status = 'available' THEN 1 END) as available_tickets,
            COUNT(CASE WHEN status = 'reserved' THEN 1 END) as reserved_tickets,
            COUNT(CASE WHEN status = 'sold' THEN 1 END) as sold_tickets,
            COUNT(CASE WHEN status = 'checked_in' THEN 1 END) as checked_in_tickets,
            COUNT(CASE WHEN status = 'cancelled' THEN 1 END) as cancelled_tickets,
            COUNT(CASE WHEN status = 'refunded' THEN 1 END) as refunded_tickets,
            COALESCE(SUM(CASE WHEN status IN ('sold', 'checked_in') THEN final_price ELSE 0 END), 0) as total_revenue,
            COALESCE(AVG(CASE WHEN status IN ('sold', 'checked_in') THEN final_price END), 0) as avg_ticket_price
        FROM ticketing.tickets
        WHERE event_id = $1
    `
	var stats repository.TicketStats
	err = r.db.QueryRow(ctx, query, eventID).Scan(
		&stats.TotalTickets,
		&stats.AvailableTickets,
		&stats.ReservedTickets,
		&stats.SoldTickets,
		&stats.CheckedInTickets,
		&stats.CancelledTickets,
		&stats.RefundedTickets,
		&stats.TotalRevenue,
		&stats.AvgTicketPrice,
	)

	if err != nil {
		return nil, r.handleError(err, "failed to get event stats")
	}
	return &stats, nil
}

// GetReservedExpired obtiene tickets con reservas expiradas
func (r *TicketRepository) GetReservedExpired(ctx context.Context) ([]*entities.Ticket, error) {
	query := `
        SELECT 
            id, public_uuid, ticket_type_id, event_id, customer_id, order_id,
            code, secret_hash, qr_code_data, status, final_price, currency, tax_amount,
            attendee_name, attendee_email, attendee_phone,
            checked_in_at, checked_in_by, checkin_method, checkin_location,
            reserved_at, reserved_by, reservation_expires_at,
            transfer_token, transferred_from, transferred_at,
            validation_count, last_validated_at,
            sold_at, cancelled_at, refunded_at,
            created_at, updated_at
        FROM ticketing.tickets
        WHERE status = 'reserved' AND reservation_expires_at < NOW()
    `
	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, r.handleError(err, "failed to get expired reservations")
	}

	defer rows.Close()
	var tickets []*entities.Ticket

	for rows.Next() {
		var ticket entities.Ticket
		err = rows.Scan(
			&ticket.ID, &ticket.PublicID, &ticket.TicketTypeID, &ticket.EventID, &ticket.CustomerID, &ticket.OrderID,
			&ticket.Code, &ticket.SecretHash, &ticket.QRCodeData, &ticket.Status, &ticket.FinalPrice, &ticket.Currency, &ticket.TaxAmount,
			&ticket.AttendeeName, &ticket.AttendeeEmail, &ticket.AttendeePhone,
			&ticket.CheckedInAt, &ticket.CheckedInBy, &ticket.CheckinMethod, &ticket.CheckinLocation,
			&ticket.ReservedAt, &ticket.ReservedBy, &ticket.ReservationExpiresAt,
			&ticket.TransferToken, &ticket.TransferredFrom, &ticket.TransferredAt,
			&ticket.ValidationCount, &ticket.LastValidatedAt,
			&ticket.SoldAt, &ticket.CancelledAt, &ticket.RefundedAt,
			&ticket.CreatedAt, &ticket.UpdatedAt,
		)

		if err != nil {
			return nil, r.handleError(err, "failed to scan expired reservation")
		}
		tickets = append(tickets, &ticket)
	}
	return tickets, nil
}

// BeginTx inicia una transacción
func (r *TicketRepository) BeginTx(ctx context.Context) (pgx.Tx, error) {
	return r.db.Begin(ctx)
}

// CreateTx crea un ticket usando una transacción existente
func (r *TicketRepository) CreateTx(
	ctx context.Context,
	tx pgx.Tx,
	ticket *entities.Ticket,

) error {
	if err := ticket.Validate(); err != nil {
		return err
	}

	query := `
        INSERT INTO ticketing.tickets (
            public_uuid,
            ticket_type_id,
            event_id,
            customer_id,
            order_id,
            code,
            secret_hash,
            qr_code_data,
            status,
            final_price,
            currency,
            tax_amount,
            attendee_name,
            attendee_email,
            attendee_phone,
            checked_in_at,
            checked_in_by,
            checkin_method,
            checkin_location,
            reserved_at,
            reserved_by,
            reservation_expires_at,
            transfer_token,
            transferred_from,
            transferred_at,
            validation_count,
            last_validated_at,
            sold_at,
            cancelled_at,
            refunded_at,
            created_at,
            updated_at
        ) VALUES (
            $1,
            $2,
            $3,
            $4,
            $5,
            $6,
            $7,
            $8,
            $9,
            $10,
            $11,
            $12,
            $13,
            $14,
            $15,
            $16,
            $17,
            $18,
            $19,
            $20,
            $21,
            $22,
            $23,
            $24,
            $25,
            $26,
            $27,
            $28,
            $29,
            $30,
            NOW(),
            NOW()
        )
        RETURNING id, created_at, updated_at
    `
	err := tx.QueryRow(
		ctx,
		query,
		ticket.PublicID,
		ticket.TicketTypeID,
		ticket.EventID,
		ticket.CustomerID,
		ticket.OrderID,
		ticket.Code,
		ticket.SecretHash,
		ticket.QRCodeData,
		ticket.Status,
		ticket.FinalPrice,
		ticket.Currency,
		ticket.TaxAmount,
		ticket.AttendeeName,
		ticket.AttendeeEmail,
		ticket.AttendeePhone,
		ticket.CheckedInAt,
		ticket.CheckedInBy,
		ticket.CheckinMethod,
		ticket.CheckinLocation,
		ticket.ReservedAt,
		ticket.ReservedBy,
		ticket.ReservationExpiresAt,
		ticket.TransferToken,
		ticket.TransferredFrom,
		ticket.TransferredAt,
		ticket.ValidationCount,
		ticket.LastValidatedAt,
		ticket.SoldAt,
		ticket.CancelledAt,
		ticket.RefundedAt,
	).Scan(
		&ticket.ID,
		&ticket.CreatedAt,
		&ticket.UpdatedAt,
	)

	if err != nil {
		return r.handleError(
			err,
			"failed to create ticket in transaction",
		)
	}
	return nil
}

// UpdateTx actualiza un ticket usando una transacción existente
func (r *TicketRepository) UpdateTx(ctx context.Context, tx pgx.Tx, ticket *entities.Ticket) error {
	query := `
        UPDATE ticketing.tickets SET
            ticket_type_id = $1,
            event_id = $2,
            customer_id = $3,
            order_id = $4,
            qr_code_data = $5,
            status = $6,
            final_price = $7,
            currency = $8,
            tax_amount = $9,
            attendee_name = $10,
            attendee_email = $11,
            attendee_phone = $12,
            checked_in_at = $13,
            checked_in_by = $14,
            checkin_method = $15,
            checkin_location = $16,
            reserved_at = $17,
            reserved_by = $18,
            reservation_expires_at = $19,
            transfer_token = $20,
            transferred_from = $21,
            transferred_at = $22,
            validation_count = $23,
            last_validated_at = $24,
            sold_at = $25,
            cancelled_at = $26,
            refunded_at = $27,
            updated_at = NOW()
        WHERE id = $28
        RETURNING updated_at
    `
	err := tx.QueryRow(ctx, query,
		ticket.TicketTypeID, ticket.EventID, ticket.CustomerID, ticket.OrderID,
		ticket.QRCodeData, ticket.Status, ticket.FinalPrice, ticket.Currency, ticket.TaxAmount,
		ticket.AttendeeName, ticket.AttendeeEmail, ticket.AttendeePhone,
		ticket.CheckedInAt, ticket.CheckedInBy, ticket.CheckinMethod, ticket.CheckinLocation,
		ticket.ReservedAt, ticket.ReservedBy, ticket.ReservationExpiresAt,
		ticket.TransferToken, ticket.TransferredFrom, ticket.TransferredAt,
		ticket.ValidationCount, ticket.LastValidatedAt,
		ticket.SoldAt, ticket.CancelledAt, ticket.RefundedAt,
		ticket.ID,
	).Scan(&ticket.UpdatedAt)

	if err != nil {
		return r.handleError(err, "failed to update ticket in transaction")
	}
	return nil
}

// GetByPublicIDForUpdate obtiene un ticket por su UUID con bloqueo FOR UPDATE
func (r *TicketRepository) GetByPublicIDForUpdate(ctx context.Context, tx pgx.Tx, publicID string) (*entities.Ticket, error) {
	query := `
        SELECT 
            id, public_uuid, ticket_type_id, event_id, customer_id, order_id,
            code, secret_hash, qr_code_data, status, final_price, currency, tax_amount,
            attendee_name, attendee_email, attendee_phone,
            checked_in_at, checked_in_by, checkin_method, checkin_location,
            reserved_at, reserved_by, reservation_expires_at,
            transfer_token, transferred_from, transferred_at,
            validation_count, last_validated_at,
            sold_at, cancelled_at, refunded_at,
            created_at, updated_at
        FROM ticketing.tickets
        WHERE public_uuid = $1
        FOR UPDATE
    `
	var ticket entities.Ticket
	var attendeeName, attendeeEmail, attendeePhone, qrCodeData *string
	var checkedInBy, reservedBy *int64
	var checkinMethod, checkinLocation *string
	var checkedInAt, reservedAt, reservationExpiresAt, soldAt, cancelledAt, refundedAt, lastValidatedAt *time.Time
	var transferredFrom *int64
	var transferToken *string

	err := tx.QueryRow(ctx, query, publicID).Scan(
		&ticket.ID, &ticket.PublicID, &ticket.TicketTypeID, &ticket.EventID, &ticket.CustomerID, &ticket.OrderID,
		&ticket.Code, &ticket.SecretHash, &qrCodeData, &ticket.Status, &ticket.FinalPrice, &ticket.Currency, &ticket.TaxAmount,
		&attendeeName, &attendeeEmail, &attendeePhone,
		&checkedInAt, &checkedInBy, &checkinMethod, &checkinLocation,
		&reservedAt, &reservedBy, &reservationExpiresAt,
		&transferToken, &transferredFrom, &ticket.TransferredAt,
		&ticket.ValidationCount, &lastValidatedAt,
		&soldAt, &cancelledAt, &refundedAt,
		&ticket.CreatedAt, &ticket.UpdatedAt,
	)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repository.ErrTicketNotFound
		}
		return nil, r.handleError(err, "failed to get ticket for update")
	}

	ticket.AttendeeName = attendeeName
	ticket.AttendeeEmail = attendeeEmail
	ticket.AttendeePhone = attendeePhone
	ticket.QRCodeData = qrCodeData
	ticket.CheckedInAt = checkedInAt
	ticket.CheckedInBy = checkedInBy
	ticket.CheckinMethod = checkinMethod
	ticket.CheckinLocation = checkinLocation
	ticket.ReservedAt = reservedAt
	ticket.ReservedBy = reservedBy
	ticket.ReservationExpiresAt = reservationExpiresAt
	ticket.TransferToken = transferToken
	ticket.TransferredFrom = transferredFrom
	ticket.LastValidatedAt = lastValidatedAt
	ticket.SoldAt = soldAt
	ticket.CancelledAt = cancelledAt
	ticket.RefundedAt = refundedAt
	return &ticket, nil
}

func (r *TicketRepository) CheckInTx(
	ctx context.Context,
	tx pgx.Tx,
	ticketID int64,
	checkedInAt time.Time,
	method string,
	location string,
	checkedBy *int64,
) error {
	query := `
		UPDATE ticketing.tickets
		SET
			status = 'checked_in',
			checked_in_at = $1,
			checked_in_by = $2,
			checkin_method = $3,
			checkin_location = $4,
			validation_count = validation_count + 1,
			last_validated_at = $1,
			updated_at = $1
		WHERE id = $5
		  AND status = 'sold'
		  AND checked_in_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM billing.refund_ticket_holds h WHERE h.ticket_id=ticketing.tickets.id)
	`

	cmdTag, err := tx.Exec(
		ctx,
		query,
		checkedInAt,
		checkedBy,
		method,
		location,
		ticketID,
	)
	if err != nil {
		return r.handleError(
			err,
			"failed to check in ticket in transaction",
		)
	}

	if cmdTag.RowsAffected() != 1 {
		return repository.ErrTicketNotAvailable
	}

	return nil
}

// FindByOrderIDForUpdate obtiene y bloquea todos los tickets de una orden.
// El ORDER BY id garantiza un orden determinista de adquisición de locks.
func (r *TicketRepository) FindByOrderIDForUpdate(
	ctx context.Context,
	tx pgx.Tx,
	orderID int64,

) ([]*entities.Ticket, error) {
	query := `
        SELECT
            id, public_uuid, ticket_type_id, event_id, customer_id, order_id,
            code, secret_hash, qr_code_data, status, final_price, currency, tax_amount,
            attendee_name, attendee_email, attendee_phone,
            checked_in_at, checked_in_by, checkin_method, checkin_location,
            reserved_at, reserved_by, reservation_expires_at,
            transfer_token, transferred_from, transferred_at,
            validation_count, last_validated_at,
            sold_at, cancelled_at, refunded_at,
            created_at, updated_at
        FROM ticketing.tickets
        WHERE order_id = $1
        ORDER BY id
        FOR UPDATE
    `
	rows, err := tx.Query(ctx, query, orderID)

	if err != nil {
		return nil, r.handleError(err, "failed to get order tickets for update")
	}

	defer rows.Close()
	tickets := make([]*entities.Ticket, 0)

	for rows.Next() {
		var ticket entities.Ticket
		var attendeeName, attendeeEmail, attendeePhone, qrCodeData *string
		var checkedInBy, reservedBy *int64
		var checkinMethod, checkinLocation *string
		var checkedInAt, reservedAt, reservationExpiresAt *time.Time
		var soldAt, cancelledAt, refundedAt, lastValidatedAt *time.Time
		var transferredFrom *int64
		var transferToken *string

		err := rows.Scan(
			&ticket.ID,
			&ticket.PublicID,
			&ticket.TicketTypeID,
			&ticket.EventID,
			&ticket.CustomerID,
			&ticket.OrderID,
			&ticket.Code,
			&ticket.SecretHash,
			&qrCodeData,
			&ticket.Status,
			&ticket.FinalPrice,
			&ticket.Currency,
			&ticket.TaxAmount,
			&attendeeName,
			&attendeeEmail,
			&attendeePhone,
			&checkedInAt,
			&checkedInBy,
			&checkinMethod,
			&checkinLocation,
			&reservedAt,
			&reservedBy,
			&reservationExpiresAt,
			&transferToken,
			&transferredFrom,
			&ticket.TransferredAt,
			&ticket.ValidationCount,
			&lastValidatedAt,
			&soldAt,
			&cancelledAt,
			&refundedAt,
			&ticket.CreatedAt,
			&ticket.UpdatedAt,
		)

		if err != nil {
			return nil, r.handleError(err, "failed to scan order ticket for update")
		}

		ticket.AttendeeName = attendeeName
		ticket.AttendeeEmail = attendeeEmail
		ticket.AttendeePhone = attendeePhone
		ticket.QRCodeData = qrCodeData
		ticket.CheckedInAt = checkedInAt
		ticket.CheckedInBy = checkedInBy
		ticket.CheckinMethod = checkinMethod
		ticket.CheckinLocation = checkinLocation
		ticket.ReservedAt = reservedAt
		ticket.ReservedBy = reservedBy
		ticket.ReservationExpiresAt = reservationExpiresAt
		ticket.TransferToken = transferToken
		ticket.TransferredFrom = transferredFrom
		ticket.LastValidatedAt = lastValidatedAt
		ticket.SoldAt = soldAt
		ticket.CancelledAt = cancelledAt
		ticket.RefundedAt = refundedAt
		tickets = append(tickets, &ticket)
	}

	if err := rows.Err(); err != nil {
		return nil, r.handleError(err, "failed while reading order tickets for update")
	}
	return tickets, nil
}

// SaveStripeEvent registra un evento Stripe sin marcarlo todavía como procesado.
// Retorna true si el evento fue insertado y false si ya existía.
func (r *PaymentRepository) SaveStripeEvent(
	ctx context.Context,
	eventID string,
	eventType string,
	payload []byte,

) (bool, error) {
	query := `
        INSERT INTO audit.stripe_events (
            event_id,
            event_type,
            payload,
            processed_at,
            created_at
        )

        VALUES ($1, $2, $3, NULL, NOW())
        ON CONFLICT (event_id) DO NOTHING
    `
	result, err := r.db.Exec(ctx, query, eventID, eventType, payload)
	if err != nil {
		return false, err
	}
	return result.RowsAffected() > 0, nil
}

// IsStripeEventProcessed indica si un evento Stripe ya terminó
// satisfactoriamente su procesamiento.
func (r *PaymentRepository) IsStripeEventProcessed(
	ctx context.Context,
	eventID string,
) (bool, error) {

	query := `
        SELECT processed_at IS NOT NULL
        FROM audit.stripe_events
        WHERE event_id = $1
    `
	var processed bool
	err := r.db.QueryRow(ctx, query, eventID).Scan(&processed)

	if err != nil {
		return false, err
	}

	return processed, nil
}

// MarkStripeEventProcessed marca el evento como procesado solamente
func (r *PaymentRepository) MarkStripeEventProcessed(
	ctx context.Context,
	eventID string,
) error {

	query := `
        UPDATE audit.stripe_events
        SET processed_at = COALESCE(processed_at, NOW())
        WHERE event_id = $1

    `
	result, err := r.db.Exec(ctx, query, eventID)
	if err != nil {
		return err
	}

	if result.RowsAffected() == 0 {
		return fmt.Errorf(
			"stripe event %s does not exist",
			eventID,
		)
	}

	return nil
}
