# A5.1 release gates (WIP; no production authorization)

This document coordinates the five A5.1 repositories. It is a preparation
record, not an instruction to deploy. A5.1.01–.24 have local PASS evidence in
`a5-checklist.md`; A5.1.25 and production acceptance remain open.

## Verified local evidence and current candidates

The coordinated PRs remain drafts: protobuf #2, DB #4, Server #15, Gateway #5,
Front #5. No merge or deployment was performed. Candidate revisions:

| Repository | Tested code revision | Evidence |
| --- | --- | --- |
| protobuf | `2350baff027dfaf5385a6d13c88ec7276e419c0e` | Contract CI 51471832093 PASS: fixed protoc 32.1, Go generator 1.36.11, gRPC generator 1.6.2, Gateway generator 2.28.0; generated Go files reproduce without overwrite; independent module vet/test. |
| DB | `302138990ec237e81f79885d24a1d6b6f0b07735` | Earlier CI 51471848411 PASS for fresh/upgrade; new local regression adds logical dump/restore PASS. Fresh 1–28 and upgrade from 16 to 28 in networkless PG18/PostGIS; synthetic user/guest rows retained; final/restored schemas equal; exact disposable container removed. Historical migrations unchanged. Final CI of this revision must be checked. |
| Front | `e75d9e4d1e49a7d2471a4064d1828ab14437c76f` | CI 51473645555 PASS: locked install, TypeScript, lint, 22 functional tests and production build. Six loopback Edge regressions also PASS locally (registration, checkout tabs, Stripe return, admin, organizer, refunds). |
| Server | `2850f9a2873af9ddf34469240a0ec497423516ec` | Linux Server/Worker standalone build PASS; normal build excludes isolated Stripe files. CI 51473763314 PASS including actual image build after correcting Dockerfile to compile complete `./cmd`; A3 CI 51473763300 PASS. |
| Gateway | `80e1fae3aa636e93e68e2de858f76d713cfb8ebf` | Linux standalone build PASS; CI 51473992933 PASS including actual image build. Private runtime files excluded from Docker context. |

Server and Gateway pin protobuf `f9802713714b51bbc47ee72721cf70f0c1a928a2`;
the later protobuf revision above only adds verification/CI and leaves the
contract unchanged. Both consumers build with `GOWORK=off`. The earlier
full-stack synthetic evidence in the checklist remains valid for this
unchanged contract; the release must preserve it or rerun affected tests.

Front lint has zero errors and 69 warnings (unused declarations, image/perf
and similar legacy advice); there are no hook-dependency warnings. Follow-up
cleanup belongs after A5.7 and must not silently disable lint checks.

Reproduction: protobuf `pwsh -File scripts/verify-generation.ps1` with the
fixed tools on PATH; DB `python -B tests/verify_a5_migrations.py` against local
Docker; Front `npx tsc --noEmit`, `npm run lint`, `npm run test:auth`,
`npm run build`. Run browser files sequentially with
`node --test --test-concurrency=1 tests/customer-registration-browser.test.mjs tests/refund-browser.test.mjs tests/organizer-panel-browser.test.mjs tests/admin-role-gate.test.mjs tests/success-return-browser.test.mjs tests/checkout-browser.test.mjs`.
Parallel browser runs share `.next/dev` and failed on its lock; serial execution
passed all six. Do not disable the real Gateway limits or change firewall rules.

The synthetic logical backup restored successfully with SHA-256
`c672600e226a09841d06e0061d8a852b8e8892ed89eeb6ab58702cfbe0482aeb`.
An initial byte comparison failed because PG18 deparsed varchar-array casts
element by element after restore. The checker now normalizes only that exact
literal-cast equivalence and the randomized pg_dump restrict key; every
constraint/value/operator remains compared. The fixture and its anonymous
Docker volume were removed by container ID after checking its test label.

**Current local blocker:** .25 stays PARTIAL while the real refund guest-code
transport requires SES credentials in Server. Successful simulated .22 tests
are retained, but they do not establish compatibility with the existing
production Worker credential boundary. The next technical unit must move
that dispatch to the durable Worker path, test uncertain results, expiry and
guest recovery, and update the affected release artifacts before any flag-on
request. No change to IAM, IMDS or production is authorized by this document.

These are source/build validations. They do not provide a production GHCR
manifest digest, current AWS state, a fresh external production backup, an
authorized migration, active alarms or a working deployed UI. Those remain
unexecuted gates below. The previous-schema fixture is synthetic and does not
prove compatibility with every possible production row; restore/preflight
must check production-specific constraints before migration 17.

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
   The default Server refund guest-code adapter is an SES sender, whereas
   the production IMDS/IAM guard intentionally isolates SES credentials to
   Email Worker. Before enabling `OSMI_TICKET_REFUNDS_ENABLED`, resolve that
   transport compatibility through the approved Worker boundary; do not grant
   Server new SES/IMDS access or claim that flag-on production is already
   validated. The current A5.1 release keeps the flag off.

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
