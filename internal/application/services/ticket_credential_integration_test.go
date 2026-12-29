package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	ticketdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/ticket"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
)

func TestVerifyTicketCredentialIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)

	ctx, cancel := context.WithTimeout(
		context.Background(),
		30*time.Second,
	)
	defer cancel()

	// ========================================================
	// CREDENTIAL SERVICE
	// ========================================================

	credentialService, err := security.NewTicketCredentialService(
		"k1",
		[]byte("0123456789abcdef0123456789abcdef"),
	)
	if err != nil {
		t.Fatalf(
			"create ticket credential service: %v",
			err,
		)
	}

	ticketRepo := postgres.NewTicketRepository(pool)

	service := NewTicketService(
		ticketRepo,
		nil,
		postgres.NewEventRepository(pool),
		nil,
		nil,
		credentialService,
	)

	// ========================================================
	// UNIQUE FIXTURE
	// ========================================================

	suffix := time.Now().UnixNano()

	organizerSlug := fmt.Sprintf(
		"credential-integration-organizer-%d",
		suffix,
	)

	eventSlug := fmt.Sprintf(
		"credential-integration-event-%d",
		suffix,
	)

	// --------------------------------------------------------
	// ORGANIZER
	// --------------------------------------------------------

	var organizerID int64

	err = pool.QueryRow(
		ctx,
		`
		INSERT INTO ticketing.organizers (
			name,
			slug,
			contact_email
		)
		VALUES ($1, $2, $3)
		RETURNING id
		`,
		"Credential Integration Organizer",
		organizerSlug,
		"credential-integration@example.com",
	).Scan(&organizerID)
	if err != nil {
		t.Fatalf(
			"create organizer fixture: %v",
			err,
		)
	}

	// --------------------------------------------------------
	// EVENT
	// --------------------------------------------------------

	var eventID int64
	var eventPublicID string

	err = pool.QueryRow(
		ctx,
		`
		INSERT INTO ticketing.events (
			organizer_id,
			slug,
			name,
			starts_at,
			ends_at
		)
		VALUES (
			$1,
			$2,
			$3,
			NOW() + INTERVAL '1 day',
			NOW() + INTERVAL '1 day 2 hours'
		)
		RETURNING id, public_uuid::text
`,
		organizerID,
		eventSlug,
		"Credential Integration Event",
	).Scan(&eventID, &eventPublicID)
	if err != nil {
		t.Fatalf(
			"create event fixture: %v",
			err,
		)
	}

	// --------------------------------------------------------
	// TICKET TYPE
	// --------------------------------------------------------

	var ticketTypeID int64

	err = pool.QueryRow(
		ctx,
		`
		INSERT INTO ticketing.ticket_types (
			event_id,
			name,
			base_price,
			currency,
			total_quantity,
			reserved_quantity,
			sold_quantity
		)
		VALUES (
			$1,
			$2,
			10.00,
			'MXN',
			10,
			1,
			4
		)
		RETURNING id
		`,
		eventID,
		fmt.Sprintf(
			"Credential Integration Ticket %d",
			suffix,
		),
	).Scan(&ticketTypeID)
	if err != nil {
		t.Fatalf(
			"create ticket type fixture: %v",
			err,
		)
	}

	// ========================================================
	// CLEANUP
	// ========================================================

	var createdTicketIDs []int64

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cleanupCancel()

		for _, ticketID := range createdTicketIDs {
			_, _ = pool.Exec(
				cleanupCtx,
				`
				DELETE FROM ticketing.tickets
				WHERE id = $1
				`,
				ticketID,
			)
		}

		_, _ = pool.Exec(
			cleanupCtx,
			`
			DELETE FROM ticketing.ticket_types
			WHERE id = $1
			`,
			ticketTypeID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`
			DELETE FROM ticketing.events
			WHERE id = $1
			`,
			eventID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`
			DELETE FROM ticketing.organizers
			WHERE id = $1
			`,
			organizerID,
		)
	})

	// ========================================================
	// HELPER: CREATE SIGNED TICKET
	// ========================================================

	createTicket := func(
		t *testing.T,
		status string,
	) (
		int64,
		string,
		string,
	) {
		t.Helper()

		publicID := uuid.New().String()

		credential, err := credentialService.Sign(
			publicID,
		)
		if err != nil {
			t.Fatalf(
				"sign %s ticket credential: %v",
				status,
				err,
			)
		}

		code := fmt.Sprintf(
			"CRED-%s-%s",
			strings.ToUpper(status),
			uuid.New().String()[:8],
		)

		var ticketID int64

		switch status {
		case "checked_in":
			err = pool.QueryRow(
				ctx,
				`
				INSERT INTO ticketing.tickets (
					public_uuid,
					ticket_type_id,
					event_id,
					code,
					secret_hash,
					qr_code_data,
					status,
					final_price,
					currency,
					sold_at,
					checked_in_at,
					created_at,
					updated_at
				)
				VALUES (
					$1,
					$2,
					$3,
					$4,
					$5,
					$6,
					'checked_in',
					10.00,
					'MXN',
					NOW(),
					NOW(),
					NOW(),
					NOW()
				)
				RETURNING id
				`,
				publicID,
				ticketTypeID,
				eventID,
				code,
				uuid.New().String(),
				credential,
			).Scan(&ticketID)

		case "reserved":
			err = pool.QueryRow(
				ctx,
				`
				INSERT INTO ticketing.tickets (
					public_uuid,
					ticket_type_id,
					event_id,
					code,
					secret_hash,
					qr_code_data,
					status,
					final_price,
					currency,
					reserved_at,
					reservation_expires_at,
					created_at,
					updated_at
				)
				VALUES (
					$1,
					$2,
					$3,
					$4,
					$5,
					$6,
					'reserved',
					10.00,
					'MXN',
					NOW(),
					NOW() + INTERVAL '15 minutes',
					NOW(),
					NOW()
				)
				RETURNING id
				`,
				publicID,
				ticketTypeID,
				eventID,
				code,
				uuid.New().String(),
				credential,
			).Scan(&ticketID)

		case "refunded":
			err = pool.QueryRow(
				ctx,
				`
				INSERT INTO ticketing.tickets (
					public_uuid,
					ticket_type_id,
					event_id,
					code,
					secret_hash,
					qr_code_data,
					status,
					final_price,
					currency,
					sold_at,
					refunded_at,
					created_at,
					updated_at
				)
				VALUES (
					$1,
					$2,
					$3,
					$4,
					$5,
					$6,
					'refunded',
					10.00,
					'MXN',
					NOW(),
					NOW(),
					NOW(),
					NOW()
				)
				RETURNING id
				`,
				publicID,
				ticketTypeID,
				eventID,
				code,
				uuid.New().String(),
				credential,
			).Scan(&ticketID)

		case "cancelled":
			err = pool.QueryRow(
				ctx,
				`
				INSERT INTO ticketing.tickets (
					public_uuid,
					ticket_type_id,
					event_id,
					code,
					secret_hash,
					qr_code_data,
					status,
					final_price,
					currency,
					cancelled_at,
					created_at,
					updated_at
				)
				VALUES (
					$1,
					$2,
					$3,
					$4,
					$5,
					$6,
					'cancelled',
					10.00,
					'MXN',
					NOW(),
					NOW(),
					NOW()
				)
				RETURNING id
				`,
				publicID,
				ticketTypeID,
				eventID,
				code,
				uuid.New().String(),
				credential,
			).Scan(&ticketID)

		default:
			err = pool.QueryRow(
				ctx,
				`
				INSERT INTO ticketing.tickets (
					public_uuid,
					ticket_type_id,
					event_id,
					code,
					secret_hash,
					qr_code_data,
					status,
					final_price,
					currency,
					sold_at,
					created_at,
					updated_at
				)
				VALUES (
					$1,
					$2,
					$3,
					$4,
					$5,
					$6,
					$7,
					10.00,
					'MXN',
					NOW(),
					NOW(),
					NOW()
				)
				RETURNING id
				`,
				publicID,
				ticketTypeID,
				eventID,
				code,
				uuid.New().String(),
				credential,
				status,
			).Scan(&ticketID)
		}

		if err != nil {
			t.Fatalf(
				"create %s ticket fixture: %v",
				status,
				err,
			)
		}

		createdTicketIDs = append(
			createdTicketIDs,
			ticketID,
		)

		return ticketID, publicID, credential
	}

	// ========================================================
	// FIXTURES
	// ========================================================

	soldTicketID, soldPublicID, soldCredential :=
		createTicket(t, "sold")

	_, checkedPublicID, checkedCredential :=
		createTicket(t, "checked_in")

	_, reservedPublicID, reservedCredential :=
		createTicket(t, "reserved")

	_, refundedPublicID, refundedCredential :=
		createTicket(t, "refunded")

	_, cancelledPublicID, cancelledCredential :=
		createTicket(t, "cancelled")

	// ========================================================
	// SNAPSHOT BEFORE VALIDATION
	// ========================================================

	service.SetCheckInAuthorization(&boundaryAuthorizerStub{principal: &CheckInPrincipal{UserID: 42, UserPublicID: "validation-test-user", AccessRole: "checkin_staff"}})

	var beforeStatus string
	var beforeCheckedInAt *time.Time
	var beforeLastValidatedAt *time.Time
	var beforeValidationCount int
	var beforeUpdatedAt time.Time

	err = pool.QueryRow(
		ctx,
		`
		SELECT
			status,
			checked_in_at,
			last_validated_at,
			COALESCE(validation_count, 0),
			updated_at
		FROM ticketing.tickets
		WHERE id = $1
		`,
		soldTicketID,
	).Scan(
		&beforeStatus,
		&beforeCheckedInAt,
		&beforeLastValidatedAt,
		&beforeValidationCount,
		&beforeUpdatedAt,
	)
	if err != nil {
		t.Fatalf(
			"read sold ticket before validation: %v",
			err,
		)
	}

	// ========================================================
	// SOLD → VALID
	// ========================================================

	soldResult, err := service.VerifyTicketCredential(
		ctx,
		soldCredential,
		eventPublicID,
	)
	if err != nil {
		t.Fatalf(
			"verify sold credential: %v",
			err,
		)
	}

	if !soldResult.Authentic {
		t.Fatal(
			"sold credential must be authentic",
		)
	}

	if !soldResult.CanCheckIn {
		t.Fatal(
			"sold ticket must be eligible for check-in",
		)
	}

	if soldResult.Result != "VALID" {
		t.Fatalf(
			"expected VALID, got %q",
			soldResult.Result,
		)
	}

	if soldResult.TicketPublicID != soldPublicID {
		t.Fatalf(
			"expected sold public id %q, got %q",
			soldPublicID,
			soldResult.TicketPublicID,
		)
	}

	// ========================================================
	// CHECKED_IN → ALREADY_CHECKED_IN
	// ========================================================

	checkedResult, err := service.VerifyTicketCredential(
		ctx,
		checkedCredential,
		eventPublicID,
	)
	if err != nil {
		t.Fatalf(
			"verify checked-in credential: %v",
			err,
		)
	}

	if checkedResult.TicketPublicID != checkedPublicID {
		t.Fatalf(
			"unexpected checked-in ticket id",
		)
	}

	if !checkedResult.Authentic {
		t.Fatal(
			"checked-in credential must remain authentic",
		)
	}

	if checkedResult.CanCheckIn {
		t.Fatal(
			"checked-in ticket must not be eligible",
		)
	}

	if checkedResult.Result != "ALREADY_CHECKED_IN" {
		t.Fatalf(
			"expected ALREADY_CHECKED_IN, got %q",
			checkedResult.Result,
		)
	}

	if checkedResult.CheckedInAt == nil {
		t.Fatal(
			"checked-in ticket must expose checked_in_at",
		)
	}

	// ========================================================
	// RESERVED → NOT_PAID
	// ========================================================

	reservedResult, err := service.VerifyTicketCredential(
		ctx,
		reservedCredential,
		eventPublicID,
	)
	if err != nil {
		t.Fatalf(
			"verify reserved credential: %v",
			err,
		)
	}

	if reservedResult.TicketPublicID != reservedPublicID ||
		reservedResult.Result != "NOT_PAID" ||
		reservedResult.CanCheckIn {
		t.Fatalf(
			"unexpected reserved result: %+v",
			reservedResult,
		)
	}

	// ========================================================
	// REFUNDED → REFUNDED
	// ========================================================

	refundedResult, err := service.VerifyTicketCredential(
		ctx,
		refundedCredential,
		eventPublicID,
	)
	if err != nil {
		t.Fatalf(
			"verify refunded credential: %v",
			err,
		)
	}

	if refundedResult.TicketPublicID != refundedPublicID ||
		refundedResult.Result != "REFUNDED" ||
		refundedResult.CanCheckIn {
		t.Fatalf(
			"unexpected refunded result: %+v",
			refundedResult,
		)
	}

	// ========================================================
	// CANCELLED → CANCELLED
	// ========================================================

	cancelledResult, err := service.VerifyTicketCredential(
		ctx,
		cancelledCredential,
		eventPublicID,
	)
	if err != nil {
		t.Fatalf(
			"verify cancelled credential: %v",
			err,
		)
	}

	if cancelledResult.TicketPublicID != cancelledPublicID ||
		cancelledResult.Result != "CANCELLED" ||
		cancelledResult.CanCheckIn {
		t.Fatalf(
			"unexpected cancelled result: %+v",
			cancelledResult,
		)
	}

	// ========================================================
	// TAMPERED SIGNATURE → INVALID
	// ========================================================

	parts := strings.Split(
		soldCredential,
		".",
	)

	if len(parts) != 4 {
		t.Fatalf(
			"unexpected credential format: %q",
			soldCredential,
		)
	}

	if strings.HasSuffix(parts[3], "A") {
		parts[3] =
			parts[3][:len(parts[3])-1] + "B"
	} else {
		parts[3] =
			parts[3][:len(parts[3])-1] + "A"
	}

	tamperedCredential := strings.Join(
		parts,
		".",
	)

	_, err = service.VerifyTicketCredential(
		ctx,
		tamperedCredential,
		eventPublicID,
	)

	if !errors.Is(
		err,
		ErrTicketCredentialInvalid,
	) {
		t.Fatalf(
			"expected invalid credential error, got %v",
			err,
		)
	}

	// ========================================================
	// AUTHENTIC CREDENTIAL + NONEXISTENT UUID → NOT FOUND
	// ========================================================

	missingPublicID := uuid.New().String()

	missingCredential, err := credentialService.Sign(
		missingPublicID,
	)
	if err != nil {
		t.Fatalf(
			"sign missing credential: %v",
			err,
		)
	}

	_, err = service.VerifyTicketCredential(
		ctx,
		missingCredential,
		eventPublicID,
	)

	if !errors.Is(
		err,
		ErrTicketCredentialTicketNotFound,
	) {
		t.Fatalf(
			"expected ticket not found error, got %v",
			err,
		)
	}

	// ========================================================
	// VERIFY MUST BE NON-DESTRUCTIVE
	// ========================================================

	var afterStatus string
	var afterCheckedInAt *time.Time
	var afterLastValidatedAt *time.Time
	var afterValidationCount int
	var afterUpdatedAt time.Time

	err = pool.QueryRow(
		ctx,
		`
		SELECT
			status,
			checked_in_at,
			last_validated_at,
			COALESCE(validation_count, 0),
			updated_at
		FROM ticketing.tickets
		WHERE id = $1
		`,
		soldTicketID,
	).Scan(
		&afterStatus,
		&afterCheckedInAt,
		&afterLastValidatedAt,
		&afterValidationCount,
		&afterUpdatedAt,
	)
	if err != nil {
		t.Fatalf(
			"read sold ticket after validation: %v",
			err,
		)
	}

	if afterStatus != beforeStatus {
		t.Fatalf(
			"validation mutated status: before=%q after=%q",
			beforeStatus,
			afterStatus,
		)
	}

	if afterCheckedInAt != nil ||
		beforeCheckedInAt != nil {
		t.Fatal(
			"validation must not set checked_in_at",
		)
	}

	if afterValidationCount != beforeValidationCount {
		t.Fatalf(
			"validation mutated validation_count: before=%d after=%d",
			beforeValidationCount,
			afterValidationCount,
		)
	}

	if !sameOptionalTime(
		beforeLastValidatedAt,
		afterLastValidatedAt,
	) {
		t.Fatal(
			"validation mutated last_validated_at",
		)
	}

	if !afterUpdatedAt.Equal(beforeUpdatedAt) {
		t.Fatalf(
			"validation performed an unexpected database update: before=%s after=%s",
			beforeUpdatedAt,
			afterUpdatedAt,
		)
	}

	t.Logf(
		"ticket credential validation passed: sold=%s checked=%s reserved=%s refunded=%s cancelled=%s",
		soldResult.Result,
		checkedResult.Result,
		reservedResult.Result,
		refundedResult.Result,
		cancelledResult.Result,
	)

	// A transfer must both change ownership atomically and revoke the old QR.
	var ownerID, recipientA, recipientB int64
	var accountIDs []int64
	var accountPublicIDs []string
	for _, destination := range []*int64{&ownerID, &recipientA, &recipientB} {
		email := "transfer-" + uuid.NewString() + "@example.invalid"
		var userID int64
		var publicID string
		if err := pool.QueryRow(ctx, `INSERT INTO auth.users(email,password_hash,is_active) VALUES ($1,'test-only',true) RETURNING id,public_uuid::text`, email).Scan(&userID, &publicID); err != nil {
			t.Fatal(err)
		}
		accountIDs = append(accountIDs, userID)
		accountPublicIDs = append(accountPublicIDs, publicID)
		if err := pool.QueryRow(ctx, `INSERT INTO crm.customers(user_id,full_name,email) VALUES ($1,$2,$3) RETURNING id`, userID, "Transfer fixture", email).Scan(destination); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if _, err := pool.Exec(cleanup, `UPDATE ticketing.tickets SET customer_id=NULL,transferred_from=NULL WHERE id=$1`, soldTicketID); err != nil {
			t.Error("detach the synthetic transfer fixture before removing its accounts")
		}
		for _, id := range []int64{ownerID, recipientA, recipientB} {
			if _, err := pool.Exec(cleanup, `DELETE FROM crm.customers WHERE id=$1`, id); err != nil {
				t.Error("remove the synthetic transfer customer")
			}
		}
		for _, id := range accountIDs {
			if _, err := pool.Exec(cleanup, `DELETE FROM auth.users WHERE id=$1`, id); err != nil {
				t.Error("remove the synthetic transfer user")
			}
		}
	})
	if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET customer_id=$1 WHERE id=$2`, ownerID, soldTicketID); err != nil {
		t.Fatal(err)
	}
	newA, err := credentialService.SignFresh(soldPublicID)
	if err != nil {
		t.Fatal(err)
	}
	newB, err := credentialService.SignFresh(soldPublicID)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, attempt := range []struct {
		recipient  int64
		credential string
	}{{recipientA, newA}, {recipientB, newB}} {
		wg.Add(1)
		go func(recipient int64, newCredential string) {
			defer wg.Done()
			results <- ticketRepo.Transfer(ctx, soldTicketID, ownerID, recipient, uuid.NewString(), newCredential)
		}(attempt.recipient, attempt.credential)
	}
	wg.Wait()
	close(results)
	var succeeded, rejected int
	for err := range results {
		if err == nil {
			succeeded++
		} else if errors.Is(err, repository.ErrTicketNotAvailable) {
			rejected++
		} else {
			t.Fatalf("unexpected transfer result: %v", err)
		}
	}
	if succeeded != 1 || rejected != 1 {
		t.Fatalf("concurrent transfer outcomes: success=%d rejected=%d", succeeded, rejected)
	}
	if _, err := service.VerifyTicketCredential(ctx, soldCredential, eventPublicID); !errors.Is(err, ErrTicketCredentialInvalid) {
		t.Fatalf("old owner's QR remained valid after transfer: %v", err)
	}
	if _, err := service.CheckInTicket(ctx, &ticketdto.CheckInTicketRequest{Credential: soldCredential, EventID: eventPublicID}); !errors.Is(err, ErrTicketCredentialInvalid) {
		t.Fatalf("old owner's QR could reach check-in after transfer: %v", err)
	}
	var currentQR string
	var currentOwner int64
	if err := pool.QueryRow(ctx, `SELECT customer_id, qr_code_data FROM ticketing.tickets WHERE id=$1`, soldTicketID).Scan(&currentOwner, &currentQR); err != nil {
		t.Fatal(err)
	}
	if !((currentOwner == recipientA && currentQR == newA) || (currentOwner == recipientB && currentQR == newB)) {
		t.Fatal("new owner and QR were not saved atomically")
	}
	if _, err := service.VerifyTicketCredential(ctx, currentQR, eventPublicID); err != nil {
		t.Fatalf("new owner's QR rejected: %v", err)
	}
	currentTicket, err := ticketRepo.GetByID(ctx, soldTicketID)
	if err != nil {
		t.Fatal(err)
	}
	access := NewBuyerAuthorizationService(postgres.NewUserRepository(pool), postgres.NewCustomerRepository(pool))
	if _, err := access.RequireTicketOwner(osmicontext.WithUserID(ctx, accountPublicIDs[0]), currentTicket); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("former owner retained private ticket access: %v", err)
	}
	recipientAccount := accountPublicIDs[1]
	if currentOwner == recipientB {
		recipientAccount = accountPublicIDs[2]
	}
	if _, err := access.RequireTicketOwner(osmicontext.WithUserID(ctx, recipientAccount), currentTicket); err != nil {
		t.Fatalf("new owner cannot retrieve current credential: %v", err)
	}
}

func sameOptionalTime(
	a *time.Time,
	b *time.Time,
) bool {
	if a == nil && b == nil {
		return true
	}

	if a == nil || b == nil {
		return false
	}

	return a.Equal(*b)
}
