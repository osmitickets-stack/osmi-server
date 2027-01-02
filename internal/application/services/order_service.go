package services

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	orderdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/order"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
)

type OrderService struct {
	checkoutAcceptanceRequired bool
	checkoutPilot              *CheckoutPilot
	orderRepo                  repository.OrderRepository
	customerRepo               repository.CustomerRepository
	ticketTypeRepo             repository.TicketTypeRepository
	ticketRepo                 repository.TicketRepository
	ticketCredential           *security.TicketCredentialService
}

func NewOrderService(
	orderRepo repository.OrderRepository,
	customerRepo repository.CustomerRepository,
	ticketTypeRepo repository.TicketTypeRepository,
	ticketRepo repository.TicketRepository,
	ticketCredential *security.TicketCredentialService,
) *OrderService {
	return &OrderService{
		orderRepo:        orderRepo,
		customerRepo:     customerRepo,
		ticketTypeRepo:   ticketTypeRepo,
		ticketRepo:       ticketRepo,
		ticketCredential: ticketCredential,
	}
}

func (s *OrderService) RequireCheckoutAcceptance() { s.checkoutAcceptanceRequired = true }

// CreateOrder crea una orden con los items seleccionados.
func (s *OrderService) CreateOrder(
	ctx context.Context,
	req *orderdto.CreateOrderRequest,
) (*entities.Order, []*entities.Ticket, error) {
	if s.ticketCredential == nil {
		return nil, nil, fmt.Errorf(
			"ticket credential service is not configured",
		)
	}

	if req == nil || strings.TrimSpace(req.CustomerEmail) == "" {
		return nil, nil, fmt.Errorf("customer email is required")
	}
	slot, err := s.checkoutPilot.admit(ctx, req.CustomerEmail)
	if err != nil {
		return nil, nil, err
	}
	if slot != "" && (len(req.Items) != 1 || req.Items[0].TicketTypeID != s.checkoutPilot.policy.TicketTypeID ||
		req.Items[0].Quantity != s.checkoutPilot.policy.Quantity) {
		return nil, nil, ErrCheckoutPilotScope
	}
	attemptID, err := uuid.Parse(req.CheckoutAttemptID)
	proofBytes, proofErr := base64.RawURLEncoding.DecodeString(req.CheckoutProof)
	if err != nil || attemptID.Version() != 4 || proofErr != nil || len(proofBytes) != 32 || len(req.CheckoutProof) != 43 {
		return nil, nil, fmt.Errorf("valid checkout attempt and proof are required")
	}
	version := req.CheckoutPolicyVersion
	needsAcceptance := s.checkoutPilot != nil || s.checkoutAcceptanceRequired || version != "" || req.CheckoutTermsAccepted
	if needsAcceptance && (!req.CheckoutTermsAccepted || !checkoutPolicyVersion.MatchString(version)) {
		return nil, nil, ErrCheckoutAcceptanceRequired
	}
	attemptKey := attemptID.String()
	var recoveryHash string
	if req.CheckoutRecoveryKey != "" {
		recoveryBytes, recoveryErr := base64.RawURLEncoding.DecodeString(req.CheckoutRecoveryKey)
		if recoveryErr != nil || len(recoveryBytes) != 32 || len(req.CheckoutRecoveryKey) != 43 {
			return nil, nil, fmt.Errorf("valid checkout recovery key is required")
		}
		sum := sha256.Sum256([]byte(req.CheckoutRecoveryKey))
		recoveryHash = hex.EncodeToString(sum[:])
	}
	tx, err := s.ticketRepo.BeginTx(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"failed to start transaction: %w",
			err,
		)
	}
	defer tx.Rollback(ctx)
	// The client-provided customer_id is never an ownership proof. The
	// gateway forwards only a validated user identity over trusted mTLS.
	// Guest orders deliberately have no customer profile association.
	var customerID *int64
	var accountName string
	if userPublicID, authenticated := osmicontext.GetUserID(ctx); authenticated {
		var id int64
		var accountEmail string
		err = tx.QueryRow(ctx, `
			SELECT c.id, c.full_name, u.email::text
			FROM auth.users u JOIN crm.customers c ON c.user_id=u.id
			WHERE u.public_uuid=$1 AND u.is_active AND c.is_active
		`, userPublicID).Scan(&id, &accountName, &accountEmail)
		if err == pgx.ErrNoRows {
			return nil, nil, fmt.Errorf("authenticated customer profile is unavailable")
		}
		if err != nil {
			return nil, nil, fmt.Errorf("load authenticated customer profile: %w", err)
		}
		if !strings.EqualFold(strings.TrimSpace(req.CustomerEmail), strings.TrimSpace(accountEmail)) {
			return nil, nil, fmt.Errorf("use the email address of your signed-in account")
		}
		customerID = &id
	}

	var totalMinor int64
	var tickets []*entities.Ticket
	var orderItems []*entities.OrderItem

	// Every checkout acquires inventory locks in the same order. Two buyers
	// selecting the same types in reverse UI order must not deadlock.
	items := append([]orderdto.CreateOrderItemRequest(nil), req.Items...)
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].TicketTypeID < items[j].TicketTypeID
	})
	customerName := strings.TrimSpace(req.CustomerName)
	if customerName == "" {
		customerName = accountName
	}
	if customerName == "" {
		customerName = "Cliente OSMI"
	}
	identity, err := json.Marshal(struct {
		Email      string                            `json:"email"`
		Name       string                            `json:"name"`
		CustomerID *int64                            `json:"customer_id"`
		Items      []orderdto.CreateOrderItemRequest `json:"items"`
	}{strings.ToLower(strings.TrimSpace(req.CustomerEmail)), customerName, customerID, items})
	if err != nil {
		return nil, nil, fmt.Errorf("encode checkout identity: %w", err)
	}
	requestHash := sha256.Sum256(identity)
	proofHash := sha256.Sum256([]byte(req.CheckoutProof))
	// The transaction lock serializes retries before any inventory reservation.
	// The database unique index is the durable second line of defense.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, attemptKey); err != nil {
		return nil, nil, fmt.Errorf("lock checkout attempt: %w", err)
	}
	if err := s.checkoutPilot.reserveSlot(ctx, tx, slot, attemptKey); err != nil {
		return nil, nil, err
	}
	var existing entities.Order
	err = tx.QueryRow(ctx, `SELECT id,public_uuid::text,status,payment_status,customer_id,
		customer_email::text,total_amount,currency,created_at,metadata
		FROM billing.orders WHERE metadata->>'checkout_attempt_id'=$1 FOR UPDATE`, attemptKey).Scan(
		&existing.ID, &existing.PublicID, &existing.Status, &existing.PaymentStatus,
		&existing.CustomerID, &existing.CustomerEmail, &existing.TotalAmount,
		&existing.Currency, &existing.CreatedAt, &existing.Metadata,
	)
	if err != nil && err != pgx.ErrNoRows {
		return nil, nil, fmt.Errorf("load checkout attempt: %w", err)
	}
	if err == nil {
		if err := s.checkoutPilot.verifyStoredScope(ctx, tx, existing.ID, existing.Metadata[checkoutPilotSlot], slot); err != nil {
			return nil, nil, err
		}
		storedProof, _ := existing.Metadata["checkout_proof_sha256"].(string)
		storedRequest, _ := existing.Metadata["checkout_request_sha256"].(string)
		storedRecovery, _ := existing.Metadata["checkout_recovery_sha256"].(string)
		expectedProof, decodeErr := hex.DecodeString(storedProof)
		if decodeErr != nil || subtle.ConstantTimeCompare(expectedProof, proofHash[:]) != 1 ||
			storedRequest != hex.EncodeToString(requestHash[:]) || storedRecovery != recoveryHash || existing.Status != "pending" ||
			existing.PaymentStatus != "pending" {
			return nil, nil, fmt.Errorf("checkout attempt is unavailable")
		}
		if needsAcceptance {
			if err := requireSavedCheckoutAcceptance(ctx, tx, existing.ID, version); err != nil {
				return nil, nil, err
			}
		}
		var expectedTickets, totalTickets, liveTickets int
		if err := tx.QueryRow(ctx, `SELECT
			(SELECT COALESCE(sum(quantity),0) FROM billing.order_items WHERE order_id=$1),
			count(*), count(*) FILTER (WHERE status='reserved' AND reservation_expires_at > NOW())
			FROM ticketing.tickets WHERE order_id=$1`, existing.ID).Scan(
			&expectedTickets, &totalTickets, &liveTickets,
		); err != nil {
			return nil, nil, fmt.Errorf("check checkout reservation: %w", err)
		}
		if expectedTickets == 0 || totalTickets != expectedTickets || liveTickets != expectedTickets {
			return nil, nil, fmt.Errorf("checkout reservation is unavailable")
		}
		if err := requireEligibleOrderOrganizers(ctx, tx, existing.ID); err != nil {
			return nil, nil, err
		}
		rows, err := tx.Query(ctx, `SELECT public_uuid::text,status,final_price
			FROM ticketing.tickets WHERE order_id=$1 AND status='reserved'
			AND reservation_expires_at > NOW() ORDER BY id`, existing.ID)
		if err != nil {
			return nil, nil, fmt.Errorf("load checkout reservation: %w", err)
		}
		var existingTickets []*entities.Ticket
		for rows.Next() {
			var ticket entities.Ticket
			if err := rows.Scan(&ticket.PublicID, &ticket.Status, &ticket.FinalPrice); err != nil {
				rows.Close()
				return nil, nil, fmt.Errorf("read checkout reservation: %w", err)
			}
			existingTickets = append(existingTickets, &ticket)
		}
		rows.Close()
		if rows.Err() != nil || len(existingTickets) != expectedTickets {
			return nil, nil, fmt.Errorf("checkout reservation is unavailable")
		}
		existing.CheckoutProof = req.CheckoutProof
		if err := tx.Commit(ctx); err != nil {
			return nil, nil, fmt.Errorf("commit checkout replay: %w", err)
		}
		return &existing, existingTickets, nil
	}
	if needsAcceptance {
		if err := requirePublishedCheckoutPolicy(ctx, tx, version); err != nil {
			return nil, nil, err
		}
	}
	for i, item := range items {
		if i > 0 && item.TicketTypeID == items[i-1].TicketTypeID {
			return nil, nil, fmt.Errorf("duplicate ticket type in order")
		}
		ticketType, err := s.ticketTypeRepo.FindByPublicID(
			ctx,
			item.TicketTypeID,
		)
		if err != nil {
			return nil, nil, fmt.Errorf(
				"ticket type not found: %w",
				err,
			)
		}

		err = s.ticketTypeRepo.ReserveTicketWithLock(
			ctx,
			tx,
			ticketType.ID,
			item.Quantity,
		)
		if err != nil {
			return nil, nil, fmt.Errorf(
				"failed to reserve tickets: %w",
				err,
			)
		}

		// The public lookup happened before the inventory lock. Read the
		// financial fields while holding that lock so an organizer's concurrent
		// price edit cannot produce a charge based on stale ticket data.
		var taxRate float64
		var unitMinor int64
		var currency string
		var eventID int64
		if err := tx.QueryRow(ctx, `
			SELECT round(base_price*100)::bigint, currency, tax_rate, event_id
			FROM ticketing.ticket_types WHERE id=$1
		`, ticketType.ID).Scan(&unitMinor, &currency, &taxRate, &eventID); err != nil {
			return nil, nil, fmt.Errorf("load locked ticket price: %w", err)
		}
		if !strings.EqualFold(currency, "MXN") {
			return nil, nil, fmt.Errorf("ticket currency is unavailable for MXN checkout")
		}
		if unitMinor < 0 || item.Quantity <= 0 || unitMinor > (1<<62)/int64(item.Quantity) {
			return nil, nil, fmt.Errorf("ticket amount is unavailable")
		}
		unitPrice := float64(unitMinor) / 100 // legacy DTO; database cents are authoritative
		itemMinor := unitMinor * int64(item.Quantity)
		if slot != "" {
			var actualEvent string
			if err := tx.QueryRow(ctx, "SELECT public_uuid::text FROM ticketing.events WHERE id=$1", eventID).Scan(&actualEvent); err != nil {
				return nil, nil, fmt.Errorf("load authorized checkout event: %w", err)
			}
			if actualEvent != s.checkoutPilot.policy.EventID || itemMinor != s.checkoutPilot.policy.AmountMinor {
				return nil, nil, ErrCheckoutPilotScope
			}
		}
		itemTotal := float64(itemMinor) / 100
		if itemMinor > (1<<63-1)-totalMinor {
			return nil, nil, fmt.Errorf("order amount is unavailable")
		}
		totalMinor += itemMinor

		orderItems = append(
			orderItems,
			&entities.OrderItem{
				TicketTypeID: ticketType.ID,
				Quantity:     item.Quantity,
				UnitPrice:    unitPrice,
				TotalPrice:   itemTotal,
			},
		)

		for i := 0; i < item.Quantity; i++ {
			ticketPublicID := uuid.New().String()

			qrCredential, err := s.ticketCredential.Sign(
				ticketPublicID,
			)
			if err != nil {
				return nil, nil, fmt.Errorf(
					"failed to generate ticket credential: %w",
					err,
				)
			}

			now := time.Now()
			reservationEnds := now.Add(15 * time.Minute)
			if slot != "" && s.checkoutPilot.policy.EndsAt.Before(reservationEnds) {
				reservationEnds = s.checkoutPilot.policy.EndsAt
			}

			ticket := &entities.Ticket{
				PublicID:     ticketPublicID,
				TicketTypeID: ticketType.ID,
				EventID:      eventID,
				CustomerID:   customerID,
				Code: fmt.Sprintf(
					"ORD-%d-%d-%s",
					eventID,
					ticketType.ID,
					uuid.New().String()[:8],
				),
				SecretHash:           uuid.New().String(),
				QRCodeData:           &qrCredential,
				Status:               "reserved",
				FinalPrice:           unitPrice,
				Currency:             currency,
				TaxAmount:            unitPrice * taxRate,
				ReservedAt:           &now,
				ReservationExpiresAt: timePtr(reservationEnds),
				CreatedAt:            now,
				UpdatedAt:            now,
			}

			err = s.ticketRepo.CreateTx(
				ctx,
				tx,
				ticket,
			)
			if err != nil {
				return nil, nil, fmt.Errorf(
					"failed to create ticket: %w",
					err,
				)
			}

			tickets = append(
				tickets,
				ticket,
			)

		}
	}
	totalAmount := float64(totalMinor) / 100

	paymentMethodStr := ""

	order := &entities.Order{
		CheckoutProof: req.CheckoutProof,
		Metadata: map[string]interface{}{
			"checkout_attempt_id":       attemptKey,
			"checkout_request_sha256":   hex.EncodeToString(requestHash[:]),
			"checkout_proof_sha256":     hex.EncodeToString(proofHash[:]),
			"checkout_proof_expires_at": time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339),
		},
		CustomerID:       customerID,
		CustomerEmail:    req.CustomerEmail,
		CustomerName:     &customerName,
		Subtotal:         totalAmount,
		TaxAmount:        0,
		ServiceFeeAmount: 0,
		DiscountAmount:   0,
		TotalAmount:      totalAmount,
		Currency:         "MXN",
		Status:           "pending",
		OrderType:        "ticket",
		PaymentMethod:    &paymentMethodStr,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
	if recoveryHash != "" {
		order.Metadata["checkout_recovery_sha256"] = recoveryHash
	}
	if slot != "" {
		order.Metadata[checkoutPilotSlot] = slot
	}

	err = s.orderRepo.CreateTx(
		ctx,
		tx,
		order,
	)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"failed to create order: %w",
			err,
		)
	}

	if needsAcceptance {
		buyerKind := "guest"
		if customerID != nil {
			buyerKind = "account"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO billing.checkout_acceptances (order_id,policy_version,buyer_kind)
			VALUES ($1,$2,$3)`, order.ID, version, buyerKind); err != nil {
			return nil, nil, fmt.Errorf("record checkout acceptance: %w", err)
		}
	}
	for _, orderItem := range orderItems {
		orderItem.OrderID = order.ID

		if err := s.orderRepo.AddItemTx(
			ctx,
			tx,
			orderItem,
		); err != nil {
			return nil, nil, fmt.Errorf(
				"failed to create order item: %w",
				err,
			)
		}
	}

	for _, ticket := range tickets {
		ticket.OrderID = &order.ID

		err = s.ticketRepo.UpdateTx(
			ctx,
			tx,
			ticket,
		)
		if err != nil {
			return nil, nil, fmt.Errorf(
				"failed to associate ticket to order: %w",
				err,
			)
		}
		// Freeze the amount actually persisted for this ticket. Current
		// checkout has no extra fees or discounts; future pricing versions
		// must allocate them before enabling a new policy.
		if _, err := tx.Exec(ctx, `INSERT INTO billing.ticket_price_snapshots
			(ticket_id,order_id,currency,face_minor,paid_minor,policy_version,
			 event_ends_at_at_sale,event_timezone_at_sale)
			SELECT t.id,t.order_id,t.currency,round(t.final_price*100)::bigint,
				round(t.final_price*100)::bigint,'checkout-zero-fees-v1',e.ends_at,e.timezone
			FROM ticketing.tickets t JOIN ticketing.events e ON e.id=t.event_id
			WHERE t.id=$1 AND t.order_id=$2`, ticket.ID, order.ID); err != nil {
			return nil, nil, fmt.Errorf("failed to snapshot ticket price: %w", err)
		}
	}
	var allocatedMinor, orderMinor int64
	if err := tx.QueryRow(ctx, `SELECT
		coalesce((SELECT sum(paid_minor) FROM billing.ticket_price_snapshots WHERE order_id=$1),0),
		round(total_amount*100)::bigint FROM billing.orders WHERE id=$1`, order.ID).
		Scan(&allocatedMinor, &orderMinor); err != nil {
		return nil, nil, fmt.Errorf("failed to verify ticket price allocation: %w", err)
	}
	if allocatedMinor != orderMinor || allocatedMinor <= 0 {
		return nil, nil, fmt.Errorf("ticket amounts do not equal the persisted order total")
	}

	if err := s.checkoutPilot.available(time.Now()); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf(
			"failed to commit transaction: %w",
			err,
		)
	}

	return order, tickets, nil
}

func timePtr(t time.Time) *time.Time {
	return &t
}

// generateTicketCode genera un código único para el ticket.
func (s *OrderService) generateTicketCode(
	eventID,
	ticketTypeID int64,
	attempt int,
) string {
	return fmt.Sprintf(
		"ORD-%d-%d-%s",
		eventID,
		ticketTypeID,
		uuid.New().String()[:8],
	)
}
