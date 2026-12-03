package email

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

type archivedDLQMessage struct {
	Body       string            `json:"Body"`
	MD5OfBody  string            `json:"MD5OfBody"`
	MessageID  string            `json:"MessageId"`
	Attributes map[string]string `json:"Attributes"`
}

type dlqArchive struct {
	Account  string               `json:"account"`
	Region   string               `json:"region"`
	QueueARN string               `json:"queue_arn"`
	Messages []archivedDLQMessage `json:"messages"`
}

func digestMatches(data []byte, expected string) bool {
	want, err := hex.DecodeString(expected)
	if err != nil || len(want) != sha256.Size {
		return false
	}
	got := sha256.Sum256(data)
	return subtle.ConstantTimeCompare(got[:], want) == 1
}

// DecodeSelectedArchivedEvent validates one privately saved DLQ event without
// receiving, deleting, moving or sending any SQS/SES message. The caller must
// supply both the archive SHA-256 and the chosen message body's SHA-256.
func DecodeSelectedArchivedEvent(
	raw []byte, archiveSHA256, bodySHA256, account, region, queueARN, sourceARN string,
) (*SESEvent, error) {
	if len(raw) == 0 || len(raw) > 10*1024*1024 || !digestMatches(raw, archiveSHA256) {
		return nil, errors.New("DLQ archive integrity check failed")
	}
	var archive dlqArchive
	if err := json.Unmarshal(raw, &archive); err != nil ||
		archive.Account != account || archive.Region != region ||
		archive.QueueARN != queueARN || len(archive.Messages) == 0 ||
		len(archive.Messages) > 100 {
		return nil, errors.New("DLQ archive origin check failed")
	}
	var selected *archivedDLQMessage
	for i := range archive.Messages {
		message := &archive.Messages[i]
		if !digestMatches([]byte(message.Body), bodySHA256) {
			continue
		}
		if selected != nil {
			return nil, errors.New("DLQ selection is not unique")
		}
		selected = message
	}
	if selected == nil || selected.MessageID == "" ||
		selected.Attributes["DeadLetterQueueSourceArn"] != sourceARN {
		return nil, errors.New("DLQ selected message origin check failed")
	}
	bodyMD5 := md5.Sum([]byte(selected.Body))
	if !strings.EqualFold(hex.EncodeToString(bodyMD5[:]), selected.MD5OfBody) {
		return nil, errors.New("DLQ selected message checksum failed")
	}
	event, err := DecodeSESEvent([]byte(selected.Body))
	if err != nil {
		return nil, errors.New("DLQ selected message is not a tracked SES event")
	}
	return event, nil
}

// RecoverSelectedArchivedEvent applies only the selected event. RecordSESEvent
// performs its normal attempt, message ID and recipient checks in PostgreSQL.
func (o *TicketEmailOutbox) RecoverSelectedArchivedEvent(
	ctx context.Context, raw []byte, archiveSHA256, bodySHA256,
	account, region, queueARN, sourceARN, approvalRef string,
) error {
	if len(approvalRef) == 0 || len(approvalRef) > 128 {
		return errors.New("separate recovery approval reference is required")
	}
	event, err := DecodeSelectedArchivedEvent(
		raw, archiveSHA256, bodySHA256, account, region, queueARN, sourceARN,
	)
	if err != nil {
		return err
	}
	return o.recordSESEvent(ctx, event, &recoveryAudit{
		archiveSHA256: archiveSHA256,
		bodySHA256:    bodySHA256,
		approvalRef:   approvalRef,
	})
}
