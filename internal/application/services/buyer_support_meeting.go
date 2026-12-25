package services

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func institutionalMeeting(origin, raw string) bool {
	base, err := url.Parse(origin)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil ||
		(base.Path != "" && base.Path != "/") || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return false
	}
	meeting, err := url.Parse(raw)
	return err == nil && len(raw) <= 350 && meeting.Scheme == "https" && strings.EqualFold(meeting.Host, base.Host) &&
		meeting.User == nil && meeting.EscapedPath() != "" && meeting.EscapedPath() != "/" &&
		!strings.ContainsAny(raw, "\r\n\\?#") && !strings.HasPrefix(meeting.Path, "//")
}

func (s *BuyerSupport) scheduleSupport(ctx context.Context, tx pgx.Tx, id uuid.UUID, row supportReviewRow, actor supportActor, input BuyerSupportDecision) error {
	start, err := time.Parse(time.RFC3339, input.MeetingStartsAt)
	if err != nil || start.Before(time.Now().Add(-time.Minute)) || start.After(time.Now().Add(7*24*time.Hour)) ||
		!institutionalMeeting(s.meetingOrigin, input.MeetingURL) {
		return ErrBuyerSupportInput
	}
	stage := 1
	if row.State == "second_review" {
		stage = 2
		if err = reviewPermitted(ctx, tx, row, actor, "approve"); err != nil {
			return err
		}
	} else if !actor.Approve || row.Owner == nil || *row.Owner != actor.ID ||
		(row.State != "in_review" && row.State != "needs_verification") {
		return ErrBuyerSupportDenied
	}
	var assigned int64
	err = tx.QueryRow(ctx, `SELECT reviewer_id FROM billing.buyer_support_meetings WHERE case_id=$1 AND stage=$2`, id, stage).Scan(&assigned)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && assigned != actor.ID {
		active, err := supportReviewerActive(ctx, tx, assigned)
		if err != nil {
			return err
		}
		if active {
			return ErrBuyerSupportDenied
		}
	}
	tag, err := tx.Exec(ctx, `INSERT INTO billing.buyer_support_meetings(case_id,stage,reviewer_id,starts_at,ends_at,join_url)
	  SELECT id,$2,$3,$4::timestamptz,$4::timestamptz+interval '45 minutes',$5 FROM billing.buyer_support_cases
	  WHERE id=$1 AND $4::timestamptz+interval '45 minutes'<receipt_expires_at
	  ON CONFLICT(case_id,stage) DO UPDATE SET reviewer_id=EXCLUDED.reviewer_id,starts_at=EXCLUDED.starts_at,
	    ends_at=EXCLUDED.ends_at,join_url=EXCLUDED.join_url`, id, stage, actor.ID, start, input.MeetingURL)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrBuyerSupportDenied
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing.buyer_support_audit(case_id,actor_id,action,reason,meeting_at)
	  VALUES($1,$2,'scheduled','institutional_call',$3)`, id, actor.ID, start)
	return err
}

func checkSupportMeeting(ctx context.Context, tx pgx.Tx, caseID, meetingID uuid.UUID, reviewer int64, action string) error {
	stage := 1
	if action == "approve" {
		stage = 2
	}
	var valid bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM billing.buyer_support_meetings
	  WHERE id=$1 AND case_id=$2 AND reviewer_id=$3 AND stage=$4 AND starts_at<=now()
	  AND starts_at>now()-interval '7 days')`, meetingID, caseID, reviewer, stage).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrBuyerSupportUnverified
	}
	return nil
}

func supportEvidenceSufficient(categories []string) bool {
	if len(categories) < 2 || len(categories) > 3 {
		return false
	}
	seen := make(map[string]bool, len(categories))
	for _, category := range categories {
		if seen[category] || (category != "institutional_record" && category != "masked_payment_record" && category != "authorization_record") {
			return false
		}
		seen[category] = true
	}
	return seen["institutional_record"] && (seen["masked_payment_record"] || seen["authorization_record"])
}

func auditSupportEvidence(ctx context.Context, tx pgx.Tx, id uuid.UUID, reviewer int64, action, reason string, categories []string) error {
	_, err := tx.Exec(ctx, `INSERT INTO billing.buyer_support_audit(case_id,actor_id,action,reason,evidence_categories)
	  VALUES($1,$2,$3,$4,$5)`, id, reviewer, action, reason, categories)
	return err
}

func removeSupportLinks(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE billing.buyer_support_meetings SET join_url=NULL WHERE case_id=$1 AND join_url IS NOT NULL`, id)
	return err
}
