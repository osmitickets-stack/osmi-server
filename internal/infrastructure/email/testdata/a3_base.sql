-- Disposable schema used only by A3 PostgreSQL integration tests.
CREATE SCHEMA billing;
CREATE SCHEMA ticketing;
CREATE SCHEMA notifications;

CREATE TABLE billing.orders (
    id bigint PRIMARY KEY,
    public_uuid uuid NOT NULL DEFAULT gen_random_uuid(),
    customer_email text NOT NULL,
    customer_name text,
    status text NOT NULL DEFAULT 'completed',
    payment_status text NOT NULL DEFAULT 'paid'
);

CREATE TABLE ticketing.events (
    id bigint PRIMARY KEY,
    name text NOT NULL,
    starts_at timestamptz NOT NULL,
    venue_name text
);
CREATE TABLE ticketing.ticket_types (
    id bigint PRIMARY KEY,
    name text NOT NULL
);
CREATE TABLE ticketing.tickets (
    id bigint PRIMARY KEY,
    order_id bigint NOT NULL REFERENCES billing.orders(id),
    ticket_type_id bigint NOT NULL REFERENCES ticketing.ticket_types(id),
    event_id bigint NOT NULL REFERENCES ticketing.events(id),
    code text NOT NULL,
    status text NOT NULL,
    qr_code_data text NOT NULL
);

CREATE TABLE public.osmi_ses_feedback_test_guard (
    marker text NOT NULL
);
INSERT INTO public.osmi_ses_feedback_test_guard(marker)
VALUES ('osmi-a3-isolated-v1');
