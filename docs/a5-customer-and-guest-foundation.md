# A5 foundation: customer registration and guest checkout

This records the earlier isolated foundation check. For the current A5.1
security status, fixes, tests and release blockers, use `a5-checklist.md` as
the single source of truth. In particular, the earlier order-ID plus Stripe-ID
confirmation described below has been replaced locally by a private checkout
proof and a POST confirmation request; neither change is deployed yet.

This work is prepared in isolated copies of `osmi-front`, `osmi-server`, and
`osmi-db`. It does not deploy to production or call live Stripe or SES.

## Public customer registration

- The public gRPC `CreateUser` handler ignores a requested privileged role.
  `UserService.Register` also forces `customer`, so another caller cannot bypass
  the handler by passing `staff` or `admin` to the service.
- The handler generates a distinct internal username. The display name remains
  the name entered by the buyer, so equal names do not collide on the unique
  username constraint.
- Registration normalizes email case; PostgreSQL migration 17 adds a unique
  case-insensitive index for account email. Login searches email without regard
  to case.
- `CreateCustomerAccount` inserts `auth.users` and `crm.customers` in the same
  PostgreSQL transaction. A failed profile insert or commit returns an error;
  no successful registration is reported for a partial account.
- The frontend logs in after successful registration and navigates to
  `/dashboard`. If automatic login fails, it directs the buyer to login without
  submitting registration again. API error bodies are not shown to customers.
- Existing guest profiles are not claimed by email. Migration 17 allows a
  distinct registered customer profile with the same email and preserves the
  guest profile and all existing order/ticket references. It keeps a unique
  registered profile per email and per user.
- A repository lookup by email now fails if it finds both a guest and a
  registered profile; callers must use a validated user ID or another specific
  ownership proof instead of choosing the first row.

## Guest checkout

- The frontend no longer lists or creates `crm.customers` merely to place an
  order. It sends order data without a client-selected `customer_id`. The server
  derives account ownership only from a validated user identity; guests retain
  `NULL` customer ownership.
- The isolated Gateway copy removes `/v1/customers` and its subpaths from the
  public route list. Guest checkout and registration no longer need that public
  profile API. This prevents unauthenticated profile creation or listing, but
  authenticated access still needs per-record authorization before release.
- Checkout stores the order ID before asking for a Stripe intent. A retry after
  an uncertain intent request reuses the same order; the server's intent
  creation serializes on the order and reuses its active intent. Refresh/back
  restore the browser cart and prepared intent for the same buyer and cart.
- `/success` displays completed only when the persisted order is `completed`
  and its payment status is `paid`. It does not create an order or payment and
  does not automatically navigate to login or staff. The server completes
  tickets and stores the email job in PostgreSQL; SES delivery is separate.
- Confirmation requires a matching order ID and Stripe payment intent ID.
  A changed single identifier is rejected before order items are loaded.

## Evidence and limits

- Twelve frontend tests cover registration/login failures, safe errors, guest
  checkout, retry/refresh behavior, pending orders, and success status. The
  isolated Next production build and TypeScript check passed.
- PostgreSQL 18 with PostGIS in an isolated local cluster runs migrations 1–17.
  Integration tests check rollback after a customer insert failure, separation
  from a historical guest profile, real customer login, and role restrictions.
- Existing isolated payment/order tests are used for compatibility; no real
  charge, purchase, ticket scan, or SES send is part of this work.
- Gateway tests confirm unauthenticated requests cannot reach customer creation,
  listing, stats, individual profiles, or profile tickets. This does not prove
  that an authenticated buyer is restricted to their own records; that server
  authorization check remains an A5 release blocker.
- The order ID plus payment intent ID is a bearer-like confirmation link. A
  leaked full link may expose the confirmation; A5 ownership/privacy work must
  replace this with a stronger proof before launch. Browser session storage
  prevents ordinary refresh/back duplication but cannot provide cross-device
  idempotency if browser state is lost. Guest recovery without email or folio
  remains part of A5.
- Production may contain partial accounts created by the old registration path
  or case-variant email duplicates. Audit them read-only before applying
  migration 17. Never automatically link historical guest purchases by email.
- The dashboard no longer displays an admin link based on an unverified browser
  token. The `/admin` route itself still relies on an unverified JWT claim in
  the Next proxy; replace it with server-verified access before release.

## Deployment dependency and rollback

Production deployment requires separate authorization. Before it: verify a
current database backup and test restoration; query for case-insensitive email
duplicates in `auth.users` and registered `crm.customers`; review migration 17
and the exact server/frontend images. Deploy migration 17 before the server
change, then the Gateway and frontend changes in one coordinated release. The
old frontend still calls the public customer endpoint during guest checkout,
so do not deploy the Gateway change on its own.

If frontend or server verification fails, restore their prior immutable images.
The new schema can remain in place safely. The migration's `down` refuses to
restore the old unique email constraint if guest and registered rows now share
an email; do not remove or merge buyer records to force rollback.
