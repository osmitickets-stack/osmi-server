// email-dlq-recover applies one audited, explicitly selected SES event from a
// private archive. It has no SQS or SES client and never sends or moves mail.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/email"
)

func fail(code string) {
	fmt.Fprintln(os.Stderr, code)
	os.Exit(1)
}

func main() {
	archivePath := flag.String("archive", "", "private DLQ archive path")
	archiveSHA := flag.String("archive-sha256", "", "verified archive SHA-256")
	bodySHA := flag.String("body-sha256", "", "selected message body SHA-256")
	account := flag.String("account", "", "expected AWS account ID")
	region := flag.String("region", "", "expected AWS region")
	queueARN := flag.String("queue-arn", "", "expected DLQ ARN")
	sourceARN := flag.String("source-arn", "", "expected source queue ARN")
	jobID := flag.Int64("job-id", 0, "expected OSMI job ID")
	beforeStatus := flag.String("before-status", "", "expected job status")
	apply := flag.Bool("apply", false, "apply one selected event; default is read-only")
	approval := flag.String("approval-ref", "", "operator's separate approval reference")
	flag.Parse()
	if *archivePath == "" || *archiveSHA == "" || *bodySHA == "" ||
		*account == "" || *region == "" || *queueARN == "" ||
		*sourceARN == "" || *jobID <= 0 || *beforeStatus == "" {
		fail("A3_ARGUMENTS_INCOMPLETE")
	}
	if *apply && *approval == "" {
		fail("A3_SEPARATE_APPROVAL_REQUIRED")
	}
	info, err := os.Stat(*archivePath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 10*1024*1024 ||
		info.Mode().Perm()&0077 != 0 {
		fail("A3_PRIVATE_ARCHIVE_REQUIRED")
	}
	raw, err := os.ReadFile(*archivePath)
	if err != nil {
		fail("A3_ARCHIVE_READ_FAILED")
	}
	event, err := email.DecodeSelectedArchivedEvent(
		raw, *archiveSHA, *bodySHA, *account, *region, *queueARN, *sourceARN,
	)
	if err != nil {
		fail("A3_ARCHIVE_VALIDATION_FAILED")
	}
	dsn := os.Getenv("OSMI_A3_DATABASE_URL")
	if dsn == "" {
		fail("A3_DATABASE_URL_REQUIRED")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		fail("A3_DATABASE_CONNECTION_FAILED")
	}
	defer pool.Close()
	var dbName string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&dbName); err != nil ||
		(dbName != "osmidb" && dbName != "osmidb_test") {
		fail("A3_DATABASE_IDENTITY_FAILED")
	}
	if dbName == "osmidb_test" {
		var marker string
		if err := pool.QueryRow(ctx,
			"SELECT marker FROM public.osmi_ses_feedback_test_guard",
		).Scan(&marker); err != nil || marker != "osmi-a3-isolated-v1" {
			fail("A3_ISOLATED_DATABASE_GUARD_FAILED")
		}
	}
	var actualJobID int64
	var status, existingSESMessageID string
	if err := pool.QueryRow(ctx, `
		SELECT j.id, j.status, COALESCE(a.ses_message_id,'')
		FROM notifications.ticket_email_attempts a
		JOIN notifications.ticket_email_jobs j ON j.id=a.job_id
		WHERE a.id=$1`, event.AttemptID,
	).Scan(&actualJobID, &status, &existingSESMessageID); err != nil ||
		actualJobID != *jobID || status != *beforeStatus ||
		(existingSESMessageID != "" && existingSESMessageID != event.Mail.MessageID) {
		fail("A3_JOB_PREFLIGHT_MISMATCH")
	}
	if !*apply {
		fmt.Println("A3_READ_ONLY_PREFLIGHT=PASS")
		return
	}
	if err := email.NewTicketEmailOutbox(pool).RecoverSelectedArchivedEvent(
		ctx, raw, *archiveSHA, *bodySHA, *account, *region, *queueARN, *sourceARN, *approval,
	); err != nil {
		fail("A3_SELECTIVE_RECOVERY_FAILED")
	}
	var after string
	if err := pool.QueryRow(ctx,
		"SELECT status FROM notifications.ticket_email_jobs WHERE id=$1", *jobID,
	).Scan(&after); err != nil {
		fail("A3_RECOVERY_POSTCHECK_FAILED")
	}
	fmt.Printf("A3_SELECTIVE_RECOVERY=PASS|BEFORE=%s|AFTER=%s\n", status, after)
}
