package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

const organizerApplicationColumns = `o.id, o.public_uuid, o.name, o.contact_email,
   COALESCE(o.approval_status,'pending'), COALESCE(o.is_active,false), COALESCE(o.is_verified,false),
   COALESCE(o.verification_status,'pending'), o.created_at`

func scanOrganizerApplication(row pgx.Row) (*entities.Organizer, error) {
	o := new(entities.Organizer)
	if err := row.Scan(&o.ID, &o.PublicID, &o.Name, &o.ContactEmail, &o.ApprovalStatus,
		&o.IsActive, &o.IsVerifiedField, &o.VerificationStatus, &o.CreatedAt); err != nil {
		return nil, err
	}
	return o, nil
}

// CreateApplication serializes submissions for one account and preserves existing profiles.
func (r *OrganizerRepository) CreateApplication(ctx context.Context, o *entities.Organizer) error {
	if o.UserID == nil {
		return repository.ErrOrganizerApplicantUnavailable
	}
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var email string
		err := tx.QueryRow(ctx, `SELECT email FROM auth.users
    WHERE id=$1 AND is_active IS TRUE AND email_verified IS TRUE FOR UPDATE`, *o.UserID).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return repository.ErrOrganizerApplicantUnavailable
		}
		if err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ticketing.organizers
   WHERE user_id=$1 AND approval_status IS DISTINCT FROM 'rejected')`, *o.UserID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return repository.ErrOrganizerApplicationExists
		}
		o.ContactEmail = email
		o.ApprovalStatus, o.VerificationStatus = "pending", "pending"
		o.IsActive, o.IsVerifiedField = false, false
		return r.createOrganizer(ctx, tx, o)
	})
}

func (r *OrganizerRepository) FindLatestApplication(ctx context.Context, userID int64) (*entities.Organizer, error) {
	o, err := scanOrganizerApplication(r.db.QueryRow(ctx, `SELECT `+organizerApplicationColumns+`
   FROM ticketing.organizers o WHERE user_id=$1
   ORDER BY (approval_status IS DISTINCT FROM 'rejected') DESC, id DESC LIMIT 1`, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return o, err
}

func (r *OrganizerRepository) ListPendingApplications(ctx context.Context) ([]*entities.Organizer, error) {
	rows, err := r.db.Query(ctx, `SELECT `+organizerApplicationColumns+` FROM ticketing.organizers o
   WHERE user_id IS NOT NULL AND approval_status='pending'
   ORDER BY created_at, id LIMIT 100`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*entities.Organizer, error) {
		return scanOrganizerApplication(row)
	})
}

// ReviewApplication updates only a linked pending profile and audits the decision atomically.
func (r *OrganizerRepository) ReviewApplication(ctx context.Context, publicID string, reviewerID int64, approved bool) (*entities.Organizer, error) {
	var reviewed *entities.Organizer
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var id int64
		var eligible bool
		err := tx.QueryRow(ctx, `SELECT o.id, COALESCE(u.is_active AND u.email_verified, false)
    FROM ticketing.organizers o JOIN auth.users u ON u.id=o.user_id
    WHERE o.public_uuid=$1 AND o.approval_status='pending'
    FOR UPDATE OF o FOR SHARE OF u`, publicID).Scan(&id, &eligible)
		if errors.Is(err, pgx.ErrNoRows) {
			return repository.ErrOrganizerApplicationNotPending
		}
		if err != nil {
			return err
		}
		if approved && !eligible {
			return repository.ErrOrganizerApplicantUnavailable
		}

		approval, verification := "rejected", "rejected"
		if approved {
			approval, verification = "approved", "verified"
		}
		row := tx.QueryRow(ctx, `
     WITH prior AS MATERIALIZED (
       SELECT id, approval_status, verification_status, is_verified, is_active
       FROM ticketing.organizers WHERE id=$1
     ), changed AS (
       UPDATE ticketing.organizers
       SET approval_status=$2, verification_status=$3, is_verified=$4, is_active=$4, updated_at=NOW()
       WHERE id=$1 AND approval_status='pending' RETURNING *
     ), audit_entry AS (
       INSERT INTO audit.data_changes(table_name,record_id,operation,old_data,new_data,changed_fields,user_id)
       SELECT 'ticketing.organizers', o.id, 'UPDATE', to_jsonb(p) - 'id',
         jsonb_build_object('approval_status',o.approval_status,'verification_status',o.verification_status,
           'is_verified',o.is_verified,'is_active',o.is_active),
         ARRAY['approval_status','verification_status','is_verified','is_active'], $5
       FROM changed o JOIN prior p ON p.id=o.id
     )
     SELECT `+organizerApplicationColumns+` FROM changed o`, id, approval, verification, approved, reviewerID)
		reviewed, err = scanOrganizerApplication(row)
		return err
	})
	if err != nil {
		return nil, err
	}
	return reviewed, nil
}
