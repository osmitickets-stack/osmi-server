# Transactional email alarms

This runbook covers the alarm delivery path and the host-side monitor for the
transactional Email Worker. It does not operate on customer messages or the SES
feedback dead-letter queue.

## Signals

The existing CloudWatch alarms watch SES account bounce and complaint rates,
the age of the SES feedback SQS queue, and visible messages in its DLQ. Their
ALARM and OK actions point to the same SNS operations topic. The email
subscription must be confirmed by the mailbox owner; CloudFormation
`CREATE_COMPLETE` alone is insufficient evidence of delivery.

The host monitor publishes three numeric metrics every minute in
`OSMI/TransactionalEmail`, dimension `Service=email-worker`:

| Metric | Meaning | Alarm |
| --- | --- | --- |
| `PipelineHealthy` | 1 only when Docker reports the Worker healthy and the Outbox database query succeeds; otherwise 0 | 2 of 3 one-minute periods below 1; missing data breaches |
| `TransportFailures10m` | SES transport failures recorded in the last ten minutes | 2 of 2 one-minute periods at or above 1 |
| `UndeliveredJobs` | Outbox jobs in `exhausted`, `rejected` or `acceptance_unknown` state | 1 one-minute period at or above 1 |

The monitor reads aggregate counts only. It never reads recipient addresses,
ticket contents, QR data or SES message IDs. The PostgreSQL statement is
limited to three seconds. A slow or unavailable database reports
`PipelineHealthy=0` and omits the two counts; it never reports a false zero.
The scan should be reviewed before the Outbox becomes large; a three-second
timeout bounds the monitor's impact but does not replace appropriate indexes.

## Safe rollout

1. Verify the current SNS topic has exactly one confirmed operations email
   subscription and the existing four alarms still target that topic. Check
   that the temporary delivery-test alarm has been removed.
2. Verify the IAM worker identity stack is healthy and its live template
   matches the repository template except for the proposed metrics policy.
   Create a change set. Require exactly one `Modify` of `AWS::IAM::Role`,
   `Replacement=False`, with no InstanceProfile or EC2 change. Execute once.
   Simulate `cloudwatch:PutMetricData` as allowed only for the namespace above.
3. On EC2, verify the Worker, Server and PostgreSQL are healthy, DB migration
   is clean at version 15, and the Outbox has no unexpected undelivered jobs.
   Verify Python can import boto3 from a system location and that `ubuntu`
   already belongs to the Docker group. Copy the monitor and two systemd
   units by checksum. Run `email_alert_metrics.py --dry-run` before enabling
   the timer. Start the oneshot service once, then enable the timer. Confirm
   `PipelineHealthy=1`, `TransportFailures10m=0`, `UndeliveredJobs=0` in
   CloudWatch and the timer is active.
4. Prepare the feedback stack template from its current live version. Require
   a change set containing only four alarm modifications (adding OK actions),
   three custom alarm additions, and removal of the obsolete SNS subscription
   logical resource. No SQS, SES, KMS, topic or policy change is acceptable.
   Execute once only after all three metrics are flowing.
5. Confirm all seven operational alarms have actions enabled and route to the
   confirmed SNS topic. Verify the direct Worker alarm is `OK`; inspect any
   other `ALARM` before treating it as a failure of the rollout. Do not
   manipulate the production DLQ to generate an alert.

The separate synthetic CloudWatch alarm test verifies both ALARM and OK email
delivery. It must be deleted after the test. SES reputation alarms are
validated by configuration and live metric reads, not by generating real
bounces or complaints; the SES mailbox simulator does not affect reputation.

## Rollback

If the host service fails before the new alarms are added, disable and stop
only `osmi-email-alert-metrics.timer` and remove only the newly installed
monitor files/units after checking their hashes. No application container or
database rollback is needed. A failed feedback stack update should use its
normal CloudFormation rollback; verify the previously confirmed SNS
subscription remains active. If the IAM policy must be removed, use a separate
reviewed change set against the worker identity stack. Never use migration
`down`, manipulate the DLQ or stop the production Email Worker as an alarm
test.
