# A5.1 release gates (WIP; no production authorization)

This document coordinates the five A5.1 repositories. It is a preparation
record, not an instruction to deploy. The local preparation for A5.1.25
is verified with the evidence below and in `a5-checklist.md`. Production
acceptance remains open and requires separate authorization.

## Verified local evidence and current candidates

The coordinated PRs remain drafts: protobuf #2, DB #4, Server #15, Gateway #5,
Front #5. No merge or deployment was performed. Prior verification
revisions follow. Use the current draft heads and their check results when
preparing the approval to merge.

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

### Refund guest recovery transport

Migration 29 extends the existing refund guest-access row and retains SES
attempts by ID. Server queues the request with the original recipient hash.
The Email Worker generates the secret in memory, atomically reserves the
send and stores its hash, then calls the existing single-attempt SES client.
An expired send lease moves to `acceptance_unknown` for reconciliation.
The Worker never returns such an attempt to pending. Explicit requests can
replace an expired code within the existing limits, and the previous code
becomes invalid. The 15-minute lifetime starts at request creation.

Changing the flag to false pauses new refund dispatch. SES feedback for a
previous attempt still uses the same attempt tag and verified envelope.
An old event changes only its attempt record and affects the current
challenge only if the attempt ID still matches. Keep the Worker and schema
that support migration 29 while feedback for those attempts can arrive.

The fixture runs the real Worker cycle in a separate Go test binary. The
SES SDK sends to a loopback HTTP endpoint with synthetic credentials. This
entry point is compiled only as a test. The production binary has the
existing IAM/IMDS setup. The old Server SES adapter was removed.

Migration 29 and transport verification:

- DB fresh 1–29, upgrade 16–29 and logical dump/restore passed in disposable
  PostgreSQL 18/PostGIS. The restored fixture preserved synthetic rows and
  equivalent schema. Backup SHA-256
  `599840fb72f9b13e7d5ba982c492a9e91c32636cdf8375d1fae1415f7a83a8ef`.
  DB candidate `d7a78b341016ff2dbb4d210c0256a42ba1a2ea8a`.
- `TestGuestTicketRefundRequestUsesPrivateProofAndExactPriceIntegration`
  passed with the race detector. It checked queue expiry, explicit renewal,
  lost result after reservation commit, competing Workers, uncertain SES
  acceptance and no automatic resend, one-folio access, code consumption,
  and late feedback after dispatch was disabled. The registration Worker and
  SES feedback regressions passed against schema 29.
- Gateway `TestA5RegistrationAuthorizationLiveStackIntegration` passed
  in 108.608 seconds. The HTTP, Gateway, mTLS, Server and DB path queued
  the request. A disabled Worker left it pending. Two enabled Worker test
  processes made exactly one simulated SES call and a restarted Worker
  made none. The buyer consumed the code to recover only that request.
- The Server and Worker built with `GOWORK=off`. The linked Server had no
  SES send entry point or EC2 role/metadata function. Server still imports
  the shared email package for the existing outbox, so a package-level
  dependency scan alone cannot identify call paths. Six offline monitor
  tests passed and the isolated aggregate SQL returned four zeros.

To reproduce the integration, use the guarded PostgreSQL/Redis fixtures on
ports 55440/56379. Build Server `./cmd` with `-tags=a5_isolated_stripe`
and the Worker harness with `go test -c -o <worker-test-binary> ./cmd/email-worker`.
Set `OSMI_TEST_DATABASE_URL` to the isolated DSN, `OSMI_A5_REDIS_URL`
to `127.0.0.1:56379`, the Server/Worker binaries in
`OSMI_A5_SERVER_BINARY` and `OSMI_A5_WORKER_TEST_BINARY`, and
`OSMI_A5_FAKE_STRIPE_BINARY=1`. From Gateway, run
`GOWORK=off go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1 -timeout 5m`.
The guard requires schema 29 clean and `psql` on PATH.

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
   version through 29, once each, with the immutable migration image. No seed,
   force or down. Require `dirty=false` and expected tables/indexes after
   each step. Review migration 17 guest profiles, 18 checkout idempotency,
   19–26 refund/pricing, 27–28 registration, and 29 refund guest delivery.
   Verify the attempt ledger, queue and lease indexes, and case-insensitive
   identity constraints before opening traffic. Keep refunds,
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
   migration 29 and Worker health. Preserve its old hash/file. Validate the
   CloudFormation change set against the expected single new registration
   alarm and existing A2 resources; stop on any extra resource change or SNS
   subscription mutation. Do not create a duplicate subscription.
5. When refund activation is separately approved, prepare the independent
   refund review monitor and timer, verify its aggregate SQL after migration
   29, and review a change set containing only the two refund alarms
   (`osmi-refund-review-open` and `osmi-refund-guest-email-attention`).
   Confirm current metrics and the existing SNS routes before activation.
   The first alarm also detects missing monitor data. The second tracks
   recently stalled, rejected and uncertain guest messages. Its response is
   to check recent aggregate counts and reconcile existing attempts. A
   buyer may request a new code within the limits when the previous code
   expires. Never redrive an uncertain code send.
6. Both Compose overrides default `OSMI_TICKET_REFUNDS_ENABLED` to false.
   Verify resolved flags agree without displaying secrets. When separately
   authorized, deploy and verify the compatible Worker before opening the
   Server refund routes. Keep the existing IAM/IMDS boundary and verify
   container health and monitor publication. Run no real test charge or refund.

## Post-change acceptance

- Confirm API and Worker health, DB version 29 clean, no unexpected checkout,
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

If guest dispatch needs to stop, disable dispatch and the Server refund
routes in a coordinated update. Keep the Worker build that recognizes
migration 29 and leave the attempt ledger in place. Check pending work,
expired send leases and SES feedback before restoring service. Migration 29
refuses downgrade when a challenge is outstanding or an attempt exists.

## Launch boundary

A5-RF remains independent. Fraud prevention, dispute tracking, acceptance
evidence, financial reconciliation and organizer-fund protection are required
before the first real charge. Proposed commissions remain inactive until their
commercial, tax, contract and quotation rules are approved. No statement here
declares the platform ready for real money.
