# A5.1 release gates (WIP; no production authorization)

This document coordinates the five A5.1 repositories. It is a preparation
record, not an instruction to deploy. A5.1.01–.24 have local PASS evidence in
`a5-checklist.md`; A5.1.25 and production acceptance remain open.

## Source and artifact gates

1. Review the full PR diff of `osmi-protobuf`, `osmi-db`, `osmi-server`,
   `osmi-gateway`, and `osmi-front` against their actual `main` commits. Do not
   merge if CI, review, dependency order, or conflicts differ from this plan.
   Server and Gateway must pin the merged protobuf revision and pass
   `GOWORK=off` build/tests. A local `go.work` cannot be a release dependency.
2. Merge only after separate authorization, in dependency order: protobuf,
   DB, Server, Gateway, Front. Record every resulting main SHA. Verify that
   Docker and Vercel workflows do not promote `latest` or production from a
   WIP branch or PR. The existing `deploy.yml` runs a general Compose update
   and must not be used for A5.1.
3. Obtain immutable image digests from the approved main SHAs, inspect OCI
   revision labels, and compare the built protobuf/API contracts. Do not infer
   deployment from a GitHub merge or mutable tag.

## Production preflight and backup gates (read-only until authorized)

1. Record current account/region, EC2 instance and volume, deployed image
   digests and container IDs/health, PostgreSQL `schema_migrations` version and
   dirty flag, queue depths, seven existing A2 alarms, SNS subscription,
   monitor/timer status, and active pending orders/refunds/registration cases.
   The last historical production version was 16; verify the live value.
2. Verify the actual Nginx → Gateway peer addresses and effective
   `TRUSTED_PROXY_CIDRS`. Only the immediate controlled proxy may be trusted;
   check that its forwarded chain cannot be supplied by a direct client.
   Inspect effective ingress configuration without printing secrets.
3. Make a new logical PostgreSQL backup and an encrypted private EBS snapshot
   with recorded hashes/IDs. Copy the logical backup outside EC2 and restore
   it in isolated PostgreSQL 18/PostGIS. Verify schema, counts and restore
   integrity before any migration. Keep prior backups and the two private DLQ
   copies intact; never replay those historical untagged events.
4. Record a bounded maintenance window, baseline of order/payment/ticket and
   QR status counts, and current container IDs. No live purchase, SES send or
   QR redemption is a release test.

## Authorized change gates (each gate must pass before the next)

1. Apply only the pending additive DB up migrations from the verified live
   version through 28, once each, with the immutable migration image. No seed,
   force or down. Require `dirty=false` and expected tables/indexes after
   each step. Review migration 17 guest profiles, 18 checkout idempotency,
   19–26 refund/pricing, 27–28 registration before execution. Keep refunds,
   proposed commissions and transfer disabled by default.
2. Deploy Server and Gateway in a coordinated maintenance window using only
   approved immutable digests. Verify mTLS, role/session/rate and checkout
   contracts before admitting new checkouts. Front must match the confirmed
   registration and checkout contracts; publish its exact approved revision
   only after API health and contract gates pass. Verify unrelated containers
   retain their IDs and health.
3. Update only the Email Worker through its existing private image/runtime
   pin files. Validate the resolved Compose model without printing secret
   values: service inventory unchanged and only Worker image differs. Use
   `--no-deps --pull never --wait`, not the general deploy workflow. Confirm
   registration loop heartbeat, SES/SQS processing health and A1/A3 metrics.
4. Install the reviewed A5 registration aggregate monitor update only after
   migration 28 and Worker health. Preserve its old hash/file. Validate the
   CloudFormation change set against the expected single new registration
   alarm and existing A2 resources; stop on any extra resource change or SNS
   subscription mutation. Do not create a duplicate subscription.
5. When the refund flag is separately approved for activation, install the
   independent refund review monitor/timer and one alarm. Validate a separate
   change set and SNS routing. A stopped refund timer must alarm. Do not
   activate refunds merely because their code or migrations are present.

## Post-change acceptance

- Confirm API and Worker health, DB version 28 clean, no unexpected checkout,
  payment, ticket, inventory or QR count changes, and expected status counts.
- Verify allowed and denied roles through synthetic or read-only checks that
  do not charge, email, refund, check in, or change production records.
- Confirm registration and refund review aggregate metrics are recent, alarm
  definitions/actions and the existing seven A2 alarm routes are correct, and
  SNS has exactly the expected confirmed subscription. A zero metric alone
  does not prove that a nonzero case will alarm; retain the isolated tests and
  require a controlled alarm verification before declaring production PASS.
- Confirm feature flags for refunds, commissions and transfers remain off
  unless separately authorized. Review logs by safe markers only, with no
  private proof, QR, mailbox code, buyer data or provider identifiers.

## Stop and reversal

Stop at any failed gate. Preserve evidence and do not retry a migration or
payment/refund request blindly. Before reverting code, inspect whether new
registration, checkout or refund states were written. Old Server/Worker images
may not understand them, and an old Worker could resend uncertain SES work.
Keep ingress closed to new checkouts if required, retain the new DB schema and
perform a forward fix or selectively revert an isolated component only after
compatibility review. A DB snapshot restore is valid only when no post-backup
financial, inventory, ticket or account writes would be lost; otherwise use
an audited forward repair. Never use an automatic `down` or restore over live
data. A rollback that reopens the known ownership/QR defects is unacceptable;
maintain access mitigation until a corrected image is ready.

## Launch boundary

A5-RF remains independent. Fraud prevention, dispute tracking, acceptance
evidence, financial reconciliation and organizer-fund protection are required
before the first real charge. Proposed commissions remain inactive until their
commercial, tax, contract and quotation rules are approved. No statement here
declares the platform ready for real money.
