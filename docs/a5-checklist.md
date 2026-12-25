# A5 — Acceso seguro a Mis boletos

**A5.6 PASS local (15/15).** La [matriz de cierre](a5-6-closure.md) conserva los quince controles y la evidencia común en PostgreSQL 32. La revocación de una recuperación excepcional invalida su QR sin rotar el original. La liberación, los requisitos operativos de A5.5 y A5-RF siguen pendientes.


**A5.5 PASS local (13/13).** La [matriz de A5.5](a5-5-closure.md) documenta los controles originales, el recorrido integrado de Edge con Stripe y SES simulados, la migración 31 y la liberación pendiente. La bandeja web, los operadores efectivos y las videollamadas institucionales siguen sujetos a validación operativa y autorización de producción. Las ramas de A5.5 parten de A5.4 y conservan su dependencia explícita.


**A5.4 PASS local (10/10).** Edge inició la recuperación sin cuenta ni folio
y comprobó entrega por el Worker con SES simulado, consulta, recarga y
cierre. La [matriz A5.4](a5-4-closure.md) registra el alcance, las pruebas
y las condiciones para liberar la migración 30.

**A5.3 PASS local (10/10).** El historial de pedidos pagados y el detalle
privado se comprobaron con Edge y PostgreSQL aislado, sin consumir boletos.
Ver [a5-3-closure.md](a5-3-closure.md) para los criterios, las pruebas y los
requisitos de liberación.

La matriz activa de A5.2 conserva los once controles originales en
[a5-2-closure.md](a5-2-closure.md). La matriz de A5.1 se conserva como evidencia
de la etapa previa y de sus puertas de liberación.

**A5.1.25, preparación local PASS.** Migración 29 y despacho durable de
códigos de invitado por Email Worker. Server persiste la solicitud y ya no
tiene un emisor SES para reembolsos. Pasaron la prueba focal con detector de
carreras, registro/feedback SES, monitores offline, base nueva y
actualizada, restauración sintética y HTTP→Gateway→mTLS→Server→DB→Worker
con dos procesos y SES simulado. La evidencia está en
`a5-1-release-gates.md`. Las puertas productivas siguen pendientes.

**Corte final de esta unidad .25:** 24 PASS local / 1 PARCIAL. Dump y restore
sintéticos del esquema 28 PASS y fixture retirado. Los cinco repositorios
tienen CI aprobado para sus candidatos documentados; el último commit DB
añade la prueba de restore y requiere confirmar su CI. Falta resolver el
transporte de recuperación de invitados de reembolso por Worker, sin dar
credenciales SES al Server; ese riesgo sí impide cerrar la compatibilidad de
liberación .25. Se conservan los PASS de comportamiento .22 con transporte
simulado. El preflight, backup externo actual, digests publicados y recursos
productivos siguen sin ejecutar y requieren autorización independiente.

**Estado vigente A5.1.25: 24 PASS local / 1 PARCIAL.** Los cinco repositorios
ya tienen CI propio aprobado para los candidatos listados en
`a5-1-release-gates.md`; Server/Gateway incluyen construcción de imagen sin
publicación. Front: lint sin errores, TypeScript, 22 tests funcionales, seis
tests Edge secuenciales y build PASS. DB fresh 1–28 y upgrade 16–28 PASS.
Protobuf reproduce los tres Go generados y compila independientemente.
Hay un bloqueo explícito antes de activar reembolsos: el envío de código de
invitado real aún usa SES desde Server y debe pasar por el Worker para
respetar IAM/IMDS. No activar el flag ni otorgar permisos como atajo. La
restauración sintética adicional y su evidencia final siguen en revisión.
No se modificó producción ni se inició A5.2.

**A5.1.25, preparación local en curso:** Server y Gateway fijan el commit
`f9802713714b` de protobuf en `go.mod`, y ambos compilan sin `go.work`
(`GOWORK=off GOPROXY=off go test ./... -run '^$' -count=1`). Las cuatro
métricas del monitor de correo y la octava alarma propuesta para retos de
registro se verificaron solo en pruebas offline/SQL aislado; CloudFormation
YAML parseó con ocho alarmas. El procedimiento coordinado y las puertas de
respaldo/reversión están en [`a5-1-release-gates.md`](a5-1-release-gates.md).
Ningún cambio de monitor, alarma, imagen, DB o configuración se aplicó en
producción. **Estado: 24 PASS local / 1 PARCIAL (.25).** PR, CI, digests
inmutables, preflight y respaldo productivos aún no están aprobados.

**Cierre local A5.1.23: PASS local; 24/25 controles PASS local y A5.1.25 PARCIAL.** La enumeración de cuentas se corrigió con registro pendiente y código de 15 minutos: `POST /v1/users` responde igual para correo nuevo o existente y no crea una cuenta antes de probar el buzón; `POST /v1/users/confirm` crea exactamente un cliente o informa de cuenta existente solo después de verificar el código. Server persiste hash de contraseña y reto pendiente; **solo Email Worker** genera el código aleatorio, conserva su hash e intento antes de una única llamada SES, y retiene resultados inciertos sin reenvío automático. Migraciones aditivas 27/28 aplicadas únicamente a `osmidb_test` (marcador `osmi-checkin-isolated-v1`, `28|false`). Pruebas focales PASS: `TestRegistrationChallengeWorkerIsolated` (dos despachadores, lease de preparación vencida, aceptación incierta y lease de envío vencida), `TestRegistrationSESEventIsolated` (eventos repetidos/fuera de orden y destinatario incorrecto), `TestPublicCustomerRegistrationAndLoginIsolated` (código vencido, usado, incorrecto, cinco intentos y confirmación concurrente), pruebas de rol y respuesta genérica, `TestRegistrationHasNarrowClientBudget`, `TestRequestIDNeverLogsArbitraryClientText`, Front `customer-auth`/`api-errors`, Edge `customer-registration-browser` y TypeScript. HTTP→Gateway→mTLS→Server→PostgreSQL con Stripe falso PASS (110.929 s) después de corregir la limpieza del fixture; estado final `osmidb_test|osmi-checkin-isolated-v1|28|false|0|0` para retos/intentos sintéticos. El primer test Edge falló por interactuar antes de la hidratación; la versión que espera el montaje de React pasó. Los logs activos modificados no imprimen errores de repositorio ni textos de clientes; el Gateway registra solo familia de ruta y usa UUID válido o genera un request ID. `X-Forwarded-For` se ignora salvo que el par directo sea un proxy configurado; la frontera real de Nginx se debe comprobar en A5.1.25. No hay prueba de entrega real SES ni despliegue. El Worker necesita monitorización de retos atrasados/`acceptance_unknown` y un gate de salud del bucle de registro en la liberación coordinada; **no declararlos instalados**. A5.1.22 conserva su PASS local y el flujo de reembolsos permanece apagado por defecto.

**Cierre local A5.1.22 (posterior a la unidad anterior): PASS local; 23/25 controles PASS local, A5.1.23 y A5.1.25 PARCIAL.** En `osmidb_test` PostgreSQL 18/PostGIS, migraciones aditivas 25 y 26 añadieron historial de asignaciones y conteo de casos sin administrador vigente, sin cambiar dinero ni QR. `TestResolveExternalRefundRequiresProviderSuccessAndExactTicketsIntegration` PASS y `go test -race` focal PASS: dos administradores compiten por un caso sin asignar y solo uno lo adquiere; un segundo administrador no puede apropiarse del caso ni consultar el proveedor para resolverlo; revocar el rol o desactivar al responsable le retira acceso, permite reasignación auditada y deja el caso visible en el contador de alerta. La resolución vuelve a comprobar al administrador y dueño del caso tras leer Stripe simulado. Requiere ID público de cada boleto, mismo pago y pedido, importe congelado exacto y éxito financiero verificado; rechaza pendiente, importe incorrecto, ID desconocido, boleto transferido y repetición. Dos conciliaciones simultáneas producen una asignación; el boleto ajeno sigue `sold` y apto para check-in. El primer ensayo de carrera falló porque la consulta combinada del dueño podía leer autorización desfasada antes de obtener el bloqueo; se separó la lectura bajo bloqueo y pasó. Otra prueba descubrió que un administrador sin asignación causaba una lectura del proveedor; ahora la asignación se comprueba antes de esa lectura y nuevamente en la transacción de escritura. Un FAIL posterior era una consulta del fixture que escogía cualquiera de dos refunds sintéticos y se acotó al ID exacto. Ninguno de esos FAIL se ocultó ni se contó como PASS.

`TestA5RegistrationAuthorizationLiveStackIntegration` PASS (99.536 s) cruzó HTTP→Gateway→mTLS→Server→PostgreSQL aislado con Stripe falso: reclamar el caso externo negó anónimo/staff/organizador, fue idempotente para el administrador, creó una sola auditoría y no alteró boletos; la ruta vinculada negó roles no financieros y resultado pendiente, conservó el hold y luego concilió éxito verificado sin segundo `CreateRefund` (contador 1). El navegador Edge `node --test tests/refund-browser.test.mjs` PASS (46.299 s) incluyó reclamación antes de conciliación; `npx tsc --noEmit`, protobuf y pruebas de frontera anónima de Gateway PASS. Guardia posterior: `osmidb_test|osmi-checkin-isolated-v1|26|false|0|0|0|0` (asignaciones/casos/solicitudes/refunds sintéticos). Los avisos SES y la recuperación de invitado previamente aprobados se conservaron sin repetirlos. **No se instaló en AWS** el monitor, servicio/timer ni la alarma de casos; validar e instalar esos recursos y verificar SNS/CloudWatch es requisito obligatorio de A5.1.25 bajo autorización independiente. El flujo de reembolsos y las tarifas comerciales siguen desactivados por defecto; producción permanece intacta.

**Seguimiento A5.1.22, regresión integral y alerta preparada:** la prueba opt-in `TestA5RegistrationAuthorizationLiveStackIntegration` PASS (95.272 s) cruzó HTTP→Gateway→mTLS→Server→PostgreSQL 18/PostGIS con Stripe/SES aislados y migración 24. Incluyó recuperación de invitado después de caducar la prueba de compra: correo ajeno no generó reto, código incorrecto/usado no abrió acceso, código válido dio un token limitado y permitió consultar solo el reembolso propio. El primer recorrido integral con carga rápida terminó FAIL por `429` del limitador real (10 rps, ráfaga 20); el fixture ahora espacia solo sus solicitudes, sin desactivar el control, y la repetición completa pasó. El test de Server PASS para `failed` tardío seguido de éxito leído directamente del proveedor; un webhook no verificado sigue bloqueado. Se preparó un monitor separado de A2 para publicar solamente conteos agregados de revisión y una plantilla de alarma que reutiliza el tema SNS existente sin crear suscripciones ni IAM; sus dos pruebas offline PASS, pero **no se instaló ni validó en AWS**. Guardia posterior `osmidb_test|osmi-checkin-isolated-v1|24|false|0|0|0`. **22 PASS local, 3 PARCIAL (.22/.23/.25).** Para cerrar .22 falta probar el recorrido HTTP administrativo de conciliación vinculada y la asignación individual de excepciones externas; la alerta requiere validación CloudFormation en la liberación autorizada. Producción sigue intacta, reembolsos y comisiones apagados.

**Actualización A5.1.22, conciliación y concurrencia (WIP local):** se conservaron los PASS previos de avisos persistentes y recuperación de invitados. Edge local con API sintética volvió a pasar después de añadir tres casos visibles: código incorrecto, vencido y usado; ninguno mostró el boleto antes del código válido. PostgreSQL aislado volvió a comprobar aviso único por transición, Delivery SES repetido sin duplicar, `acceptance_unknown` sin reenvío ciego, caducidad y límites del reto. La migración aditiva 24 crea casos duraderos de revisión con responsable, plazo y un agregado de abiertos/vencidos/sin asignar. La bandeja de administrador muestra esos datos; la prueba focal confirmó caso único y vencimiento visible. `ResolveLinkedRefund` solo consulta al proveedor: pendiente, ausente o incierto conserva hold; éxito confirmado concilia sin un nuevo CreateRefund; fracaso verificado libera únicamente el hold seleccionado, con auditoría. El adaptador Stripe prueba paginación completa y falla cerrado ante página incompleta. La carrera PostgreSQL entre conciliación, check-in y transferencia rechazó check-in/transferencia del boleto seleccionado y mantuvo válido el no seleccionado. `go test` focal Server/handlers/payment, Gateway allowlist, `npx tsc --noEmit` y Edge PASS; un primer test de transferencia falló por UUID inválido del fixture y se corrigió. Guardia de base: `osmidb_test|osmi-checkin-isolated-v1|24|false|0|0|0` (solicitudes/casos/refunds sintéticos). **Estado: 22 PASS local y 3 PARCIAL (.22, .23, .25).** .22 no cierra: el agregado y la UI no son una alerta proactiva, un caso externo aún no tiene administrador individual asignado, la ausencia de refund en una lectura no permite liberar el QR, y faltan la regresión HTTP→Gateway→mTLS→Server→DB de las rutas nuevas y el caso de éxito verificado después de un evento `failed` tardío. Flag de reembolsos y comisiones siguen apagados; producción sin cambios.

This is the single stage checklist. A local PASS does not imply a production
PASS. Production changes require separate authorization.

| Stage | Status | Evidence required before moving on |
| --- | --- | --- |
| A5.1 Security of data and endpoints | IN PROGRESS | Route and method inventory; verified ownership and role checks in Server; negative and concurrency tests; deployed revision comparison |
| A5.2 Accounts and permissions | PASS LOCAL (11/11) | See `a5-2-closure.md` for the evidence and the authorization gate for the production accounts audit. |
| A5.3 My tickets panel | PASS LOCAL (10/10) | See `a5-3-closure.md` for the evidence and the production release gates. |
| A5.4 Guest recovery | PASS LOCAL (10/10) | See `a5-4-closure.md` for the end-to-end evidence and production release gates. |
| A5.5 Wrong email and claims | PENDING | Support identity procedure and verified support channel |
| A5.6 Integrated tests | PENDING | Browser, Gateway, Server and isolated PostgreSQL flows including concurrency |
| A5.7 Production verification | PENDING | Version preflight, reviewed PRs, backups, limited deployment, rollback and production checks |

The two preliminary registration and guest checkout checks passed in isolated
tests. Neither has been deployed or verified in production.

## A5.1 findings

- Production Vercel deployment `bb3083f` uses unsigned browser token claims to
  guard `/admin`. Its API authorization has not been bypassed by this finding.
- EC2 image revisions supplied on 2026-12-07: Gateway `d7ec283`, Server
  `0daa297`. Those commits contain an overbroad anonymous Gateway allowlist and
  Server handlers that read or change customer and ticket records without an
  ownership check. Treat this as critical until corrected and deployed.
- The isolated Gateway change defines public methods and paths explicitly.
  Sensitive account, order, payment and ticket responses carry `private,
  no-store` to avoid browser/proxy caching of buyer data, authentication tokens
  or QR credentials.
  Its unit tests passed. Authenticated authorization must still be enforced by
  Server; Gateway authentication alone does not prove buyer ownership.
- Production also permits anonymous standalone `/v1/tickets/reserve`, which
  reserves inventory outside the order/payment flow. The isolated fix removes
  its public route and disables this legacy operation in Server. CreateOrder
  remains the checkout reservation path. No production inventory was touched.
- Server changes in the local copy resolve active buyer, customer, organizer,
  event and order links from PostgreSQL. Customer and user records, individual
  tickets, ticket transfers, event/category/ticket-type writes and direct
  payment creation are checked by role or owner. Client IDs, email equality
  and JWT role claims are not ownership proof.
- Transfer now uses an owner-conditional SQL update and rotates the QR in the
  same update. Validate and Check-in compare the presented signed QR to the
  current stored QR. The old QR is rejected after a transfer. An authenticated
  individual ticket read can now return the current QR only to its owner;
  even a superuser reading ticket metadata does not receive that credential.
  paginated and transfer responses omit it. The recipient still needs the
  A5.3 browser view before transfer can be enabled in production. Gateway
  defaults `ENABLE_TICKET_TRANSFERS` to false and blocks the transfer POST
  while still allowing owner-checked ticket reads; enabling it later requires
  an explicit deployment review.
- The front `/admin` gate now consults the server's current role using the
  signed token. Its local TypeScript check passed; a browser/Gateway/Server
  integration check remains.
- The live message confirmation design uses order UUID plus Stripe intent ID
  as bearer-like evidence. The local checkout now issues a random 256-bit
  proof, persists only its SHA-256 hash, requires it for intent creation and
  order confirmation for up to 24 hours for guest orders, and sends it only in POST bodies. The front keeps it in
  tab session storage and removes the Stripe return query after reading it.
  A copied order or Stripe ID alone is insufficient in the local code.
  A historical order already linked to an active buyer remains accessible to
  that buyer after proof expiry; a different buyer cannot use that exception.
  Guest orders without a valid proof remain closed to identifier-only reads.
- Public event, category and ticket-type reads are now scoped to published
  public events. Hidden and inactive ticket types are omitted for anonymous
  readers. The inventory reservation transaction checks that event and type
  are sellable before reserving, preventing direct API purchase of hidden or
  draft inventory. Checkout now reads price, currency, tax rate and event ID
  after obtaining the inventory lock. A stale preliminary ticket-type lookup
  cannot charge an old price or mix a non-MXN ticket with an MXN order.
  Duplicate line items for one ticket type cannot evade its per-order limit.
- `ListTickets` now checks the active customer link against PostgreSQL instead
  of accepting a token's user ID alone. Reservation expiry requires admin.
- The public Stripe webhook reads at most 4 MiB before forwarding to gRPC;
  an oversized body receives HTTP 413. Its signature verification and payment
  handling remain in Server. A local oversized-body test passed.
- Local evidence so far: Gateway route tests PASS; Server negative role and
  ownership tests PASS; isolated PostgreSQL transfer concurrency and old-QR
  rejection tests PASS; checkout proof hash storage PASS; frontend TypeScript
  check and checkout-flow tests PASS. PostgreSQL sale restriction and public
  event visibility tests PASS on the guarded local cluster; Server handlers,
  services, PostgreSQL repositories and security packages all passed after
  the fixture updates. The isolated stale-price integration test passed on
  2026-12-08. A separate real concurrent price-edit test passed on 2026-12-09:
  checkout was observed waiting on PostgreSQL's row lock before the editor
  committed, then order, ticket and line item used the committed new price.
  The transfer integration test also confirmed that the old owner loses QR
  access and the active recipient gains access to the rotated credential.
  These do not prove production remediation. Validate and Check-in
  remain staff/event-scoped.

## A5.1 exact pending work

1. Extend the completed HTTP → mTLS gRPC → Server → PostgreSQL buyer, guest,
   staff A/B, organizer and superuser slices to order/payment intent with a
   simulated Stripe provider, inactive staff assignments and equivalent routes.
   Keep public transfer gated off; its atomic DB test and HTTP post-transfer
   credential behavior are separate evidence.
2. Resolve compatibility for pre-existing pending orders that have no checkout
   proof before a coordinated rollout. Do not weaken proof checks by trusting
   an order ID, email address or Stripe ID. Define proof expiry and guest
   recovery with A5.4; no earlier purchase or ticket may be reassigned by
   matching an email address.
3. Give the recipient a usable browser view for the new QR before enabling
   transfer in production. The local owner-checked individual API read now
   returns `qr_credential`; A5.3 must render it without consuming the ticket.
   The Gateway gate must remain closed until that view passes A5.3.
4. Review direct payment and event-management compatibility with current
   clients. Confirm the front admin gate against a local API.
5. Document a coordinated deployment dependency. Nothing is deployed yet;
   current production findings remain active until an independently authorized
   release.

## A5.1 security register (single source)

The local version is an uncommitted isolated copy based on Gateway `9066a8a`,
Server `fe4ee2d`, Front `bb3083f` plus local protobuf changes. Production EC2
uses Gateway `d7ec283` and Server `0daa297`; production front was reported as
`bb3083f`. GitHub `main` was checked read-only on 2026-12-08 and still points
to the isolated copies' base commits: Server `fe4ee2d`, Gateway `9066a8a`,
Protobuf `b48b3f7`, Front `bb3083f`, DB `58601f0`. Local tests do not change
those versions.

| Finding | Severity | Route/area | Local correction | Evidence | Production |
| --- | --- | --- | --- | --- | --- |
| Anonymous customer and management operations | Critical | `/v1/customers*`, `/v1/events*`, `/v1/ticket-types*`, `/v1/tickets/reserve` | Exact method/path allowlist; owner/admin/organizer DB checks; standalone reserve disabled | Route and negative tests PASS; full path pending | Vulnerable revisions active |
| Cross-buyer ticket/customer/user read or mutation | Critical | `/v1/tickets*`, `/v1/customers*`, `/v1/users*` | Active DB linked owner and admin guards; legacy ID list disabled | Negative tests PASS; integrated path pending | Vulnerable revision active |
| Forged front admin role | High | `/admin` | Server-backed active role check | TypeScript PASS; browser check pending | Vulnerable front revision active |
| Guest order or Stripe IDs used as access proof | Critical | `/v1/payments/intent`, `/v1/orders/{id}/confirmation` | Private 256-bit checkout proof, 24-hour expiry, hash stored, POST body only | Hash persistence, expiry and checkout-flow PASS; HTTP integration and legacy compatibility pending | Old flow active |
| Transfer without atomic ownership/QR revocation | Critical | `/v1/tickets/{id}/transfer`, check-in and validation | Owner-conditional update plus QR rotation; current QR compared during staff validation; owner-only detail response carries it; Gateway gate closed by default | Isolated PostgreSQL concurrency and old-QR rejection PASS; browser display pending | Vulnerable revision active |
| Buyer check-in or refund/cancel state mutation | Critical if reachable | `/v1/tickets/check-in`, `/v1/tickets/validate`, ticket update/status; Stripe webhook | Event-scoped staff check for validate/check-in; generic update cannot set financial status; no direct refund/cancel RPC exists | Existing staff boundary and read-only validate tests PASS; HTTP path pending | Check-in boundary predates A5.1; general ticket update was exposed |
| Hidden/draft inventory could be reserved via direct order call | High | `/v1/orders`, public event/type reads | Locked sale, visibility and status checks; filtered public reads | PostgreSQL sale and visibility tests PASS | Old flow active |
| Price changed between inventory lookup and checkout lock | High | `/v1/orders` → Stripe amount | Read price, currency and tax under the inventory lock; reject currency other than MXN in this checkout | Isolated PostgreSQL stale-price test PASS | Old flow active |
| Unbounded public webhook request body | Medium | `POST /v1/webhooks/stripe` | Bound body at 4 MiB before gRPC; preserve existing signature verification | Oversized-body test PASS | Old flow active |
| Inactive user could list linked tickets | High | `/v1/tickets` | Resolve active DB buyer profile | Authorization unit PASS; HTTP path pending | Old flow active |
| Legacy HTTP reservation-expiry endpoint | Medium | `/v1/tickets/expire-reservations` | Active handler returns 501; do not expose it without an explicit admin gate. Separate reservation worker invokes the repository directly. | Guest 401, authenticated actors 501 and unchanged inventory in isolated HTTP stack; worker code reviewed | Current production route and worker process not attested in this unit |

The checkout proof is purposely valid for only 24 hours. It is not a durable
guest recovery mechanism. A5.4 must provide a separate identity-checked,
single-use recovery route. Existing paid orders and tickets remain in
PostgreSQL if the proof expires; a missing proof never triggers a second charge
or an automatic ownership change.

### Early security release decision

An early security release is warranted because production revisions contain
critical read and mutation flaws. It must be a coordinated, limited release
of Gateway, Server, protobuf and Front: the public route contract and checkout
proof must change together. Do not promote `latest`, run the general Compose
workflow or restart unrelated containers. Before proposing the exact command
sequence, finish compatibility tests, determine how existing pending checkouts
are drained or reconciled, capture immutable image digests and compare the
production database migration level. A backup and independent production
authorization are required. Transfer must remain unavailable until the
recipient can see the rotated QR. Rollback to the vulnerable revisions is not
an acceptable default; prepare a corrected forward image for rollback.

The initial security release must leave `ENABLE_TICKET_TRANSFERS` unset or
`false`. Keep the gate closed until A5.3 implements and tests the recipient's
browser view of the current QR. Do not interpret backend transfer tests as
authorization to enable the public transfer action.

The isolated order-price race test and the account/guest checkout and payment
expiration regression tests passed together on 2026-12-08 against PostgreSQL
18/PostGIS on `127.0.0.1:55440`. The guarded database was shut down afterward.
No real Stripe call or buyer purchase was made.

### Coordinated security-release preparation (no production change authorized)

1. Review and publish the protobuf contract first. It adds `checkout_proof`
   to order creation, intent and confirmation, changes confirmation to POST,
   and adds an owner-only `qr_credential` field to individual ticket reads.
   The local `go.work` file is a test convenience and must not be committed.
2. Review migration 17 separately as A5.2 foundation: audit case-insensitive
   account email duplicates and incomplete registered customer profiles
   without changing them. Take and verify a current database backup before
   any migration. The migration preserves guest order/ticket references.
   A minimal A5.1 authorization patch should not require this migration.
3. Review Server, Gateway and Front PRs against the exact production revisions
   and update their protobuf module dependency to the reviewed commit. Obtain
   CI results and immutable image digests; none are available for this local
   working tree yet.
4. At a separately authorized maintenance window, stop initiating new
   checkouts, wait for active browser checkouts and Stripe webhook processing
   to drain, and inspect pending orders/payment intents. Any legacy pending
   order without a proof or unsettled payment is a STOP condition for the
   cutover. Keep all existing rows; reconcile them without creating another
   charge or changing ticket ownership.
5. For a minimal A5.1 patch, apply no migration; replace only the
   `osmi-server` container, the `osmi-gateway` container and the Front
   deployment with verified pins. If review proves the registration foundation
   inseparable, return for a distinct migration 17 assessment and approval.
   Keep the A3 Email Worker digest, PostgreSQL service, Stripe settings, SES,
   alarms and other containers unchanged. Leave ticket transfers disabled.
6. Verify a new *simulated* guest and signed-in checkout through the changed
   API, negative ownership tests, Stripe webhook signature checks and the
   existing services' health. Production read-only checks can compare active
   image IDs, migration version, pending order counts and gateway HTTP status
   without creating a real charge. Any real-purchase verification would need
   separate authorization; do not invent that PASS.
7. If a stage fails, keep checkout in maintenance and repair forward with a
   reviewed image. A blind rollback to the vulnerable Gateway/Server restores
   unauthorized customer/ticket access. No database `down` or profile merge is
   part of this plan.

This procedure is not yet executable: PR review, CI, immutable digests,
backup verification and the current production preflight are outstanding.
It is presented now to ensure an early release does not silently expand the
scope or break existing payments.

### Equivalent endpoint inventory

The protobuf HTTP routes and the unified gRPC handler were compared, including
methods that the frontend does not currently call:

| Surface | Required authority in local copy | Remaining check |
| --- | --- | --- |
| Login, refresh, registration, Stripe webhook | Dedicated credentials or Stripe signature; registration always customer | HTTP flow and fake Stripe callback |
| Customer and user records, lists and stats | Linked active buyer for own record; superuser for management | Full path negative tests |
| Public event/category/type reads | Published public event; manager for private event; hidden types omitted | HTTP and PostgreSQL read tests |
| Event/category/type creation and event update | Approved organizer owner or superuser | Existing organizer client compatibility |
| Order and payment intent/confirmation | Guest or linked buyer with private checkout proof | Pre-existing checkout compatibility, full path test |
| Direct payment creation | Superuser only | No public client dependency |
| Ticket read/list/transfer | Active linked buyer and per-ticket owner; transfer conditional | Recipient QR view before release |
| Ticket update/stats/reservation expiry | Superuser for implemented management writes; HTTP expiry currently 501 for authenticated actors | Review legacy expiry route; test remaining mutations |
| Standalone ticket reserve and legacy ID lists | Unimplemented after authentication | Confirm frontend uses CreateOrder and own ticket list |
| Validate/check-in and event list for scanner | Staff, event manager or authorized organizer for that event | No buyer check-in in integrated path |
| User deletion and ticket-type update/delete | Existing unimplemented methods | No client dependency |

No public route should reach a customer profile, scanner mutation, ticket QR,
transfer or management operation. Method and path matching must remain exact;
adding a new protobuf route requires an explicit Gateway allowlist review.

**Conciliación externa A5.1.22 (2026-12-18):** `TestResolveExternalRefundRequiresProviderSuccessAndExactTicketsIntegration` PASS en PostgreSQL `osmidb_test` migración 22; `go test -race` terminó PASS tras compilar dependencias Windows. Dos administradores concurrentes produjeron una sola asignación; proveedor `pending`, importe distinto, boleto inexistente/transferido, usuario anónimo y resolución repetida fueron rechazados. Una lectura del proveedor por ID precede cualquier cambio; el QR seleccionado queda invalidado solo tras `succeeded` confirmado y el otro boleto conserva check-in. Stripe en memoria, Gateway anónimo denegado, TypeScript y Edge con API simulada PASS. El primer Edge falló por una aserción del test (`aria-label` no es texto visible); se corrigió y pasó. A5.1.22 continúa PARCIAL por avisos, invitado con prueba vencida, fallos/ambigüedad del proveedor, responsable/alerta y concurrencia restante. Producción intacta.

## A5.1 master-control crosswalk (2026-12-09)

Source: `OSMI_A5_lista_maestra_reglas_y_pruebas.md`. Statuses describe the
isolated local copy only; no control is marked as passed in production. The
original control numbers remain unchanged. `Probado PASS local` means the
named behavior was exercised, not that its entire end-to-end acceptance gate
has passed. A5.1 remains **IN PROGRESS**.

| Control | Status | Evidence and remaining limit |
| --- | --- | --- |
| A5.1.01 | Probado PASS local | All 44 protobuf method/path operations match the inventory. Gateway checks anonymous boundaries and wrong public verbs. The guarded HTTP→Gateway→mTLS→Server→PostgreSQL/Redis stack covers permitted and denied roles for catalogue, auth, health, buyer/staff/organizer/admin management and financial routes, scanner and disabled equivalents. DB snapshots show no unauthorized writes or business/financial changes on reads; event detail increments only its view counter atomically. Logout revokes its token while another buyer session remains valid. Production ingress, image and Redis configuration are separate release gates. |
| A5.1.02 | Probado PASS local | Exact public method/path allowlist and negative Gateway route tests; integrated HTTP pass pending. |
| A5.1.03 | Probado PASS local | Gateway token tests reject expired, wrong-signature/algorithm, malformed and refresh credentials; revocation fails closed. mTLS and spoofed identity-header tests PASS. Live HTTP→mTLS→Server→DB verifies effective DB roles across buyer A/B, event staff, approved organizer and admin: client-forged admin claims cannot list customers or write customer/payment records; an inactive buyer loses read and write access. The remaining exhaustive route inventory belongs to .01/.24, not this identity invariant. Production configuration remains unverified. |
| A5.1.04 | Probado PASS local | Owner alone sees current QR; buyer B/staff/organizer get 404, admin only metadata and guest 401. The undeclared code lookup is 404. After synthetic transfer the former owner gets 404, recipient gets current QR and old QR fails Validate/Check-in. Atomic transfer has its own DB regression; HTTP transfer remains disabled and must be retested before enabling. |
| A5.1.05 | Probado PASS local | Owner is derived from the active account. Status/event filters, pagination, altered customer_id and transferred-owner lists return only that account's tickets, without QR; legacy user/customer aliases return 501. Ticket and order snapshots remain unchanged. |
| A5.1.06 | Probado PASS local | Own user/customer profile and admin-only list/search/update passed; buyer B, staff and organizer cannot read A. Admin filters by email and public ID return only the requested synthetic profile after fixing service mapping. Responses contain no password hash, token or QR. Other accepted administrative filters are a future usability item, not an ownership bypass. |
| A5.1.07 | Probado PASS local | Unauthorized ticket PATCH and generic financial status changes are denied. Admin attendee PATCH changes only attendee fields; status alias remains 501. Ticket status/QR, stock and financial records are unchanged by denied operations. Provider refund settlement remains with .22. |
| A5.1.08 | Probado PASS local | CancelTicket/RefundTicket services have no registered HTTP/gRPC handler caller; status and expiry aliases return 501, and standalone reserve returns 501. The isolated reservation worker test cancels an intent before inventory release and retains stock if cancellation is uncertain. Deployed worker schedule and ingress remain release gates; enabling any dormant route requires a fresh authorization/state review. |
| A5.1.09 | Probado PASS local | Sender derived from authenticated owner, target checked and transfer gated off by default; negative owner test passes. Public transfer remains disabled. |
| A5.1.10 | Probado PASS local | Isolated PostgreSQL competing transfers yield at most one success with one owner. |
| A5.1.11 | Probado PASS local | PostgreSQL transfer rotates current QR; old QR rejected and current QR accepted. HTTP→mTLS→Server→DB Validate/Check-in also rejects the old synthetic QR in a seeded post-transfer state; recipient reads current QR. Public transfer remains gated off. |
| A5.1.12 | Probado PASS local | Buyer QR read did not consume access. Guest/buyer/event-B staff and inactive actors cannot Validate/Check-in A; event-A staff, approved organizer and admin can validate in scope. Validate leaves the ticket unchanged. First Check-in makes one audit; repeated/concurrent scanner regressions do not make a second access; transferred old QR is rejected. Production verification is a separate release gate. |
| A5.1.13 | PASS local | Scanner discovery isolates A/B; event-B staff cannot Validate/Check-in A and revoked staff loses access with a valid JWT. An approved organizer A and admin performed permitted event management; the organizer created an event, category and ticket type, while admin created an event for B, with exact owner, row count, inventory and financial state checked. The Server originally allowed event creation after approval became pending: integrated test FAIL, root cause `CanCreateEvents` ignored `approval_status`. After requiring effective `approved`, Server unit and local HTTP→Gateway→mTLS→Server→PostgreSQL tests PASS for pending and rejected: POST event/category/type and PATCH own event return 403 with no inserted rows. Inactive organizer and forged admin are denied. Production deployment remains pending. |
| A5.1.14 | PASS local | Next.js admin/scanner/organizer role and session gates PASS. Approved organizer panel uses `GET /v1/organizers/me`; the isolated Gateway→Server→PostgreSQL integration returned actual event status and two valid tickets, excluding financial estimates. Real Edge browser rendered the camelCase event contract and detail, showed revenue unavailable, and denied revoked organizer navigation. Editing uses supported PATCH; nonfunctional delete/edit links and unsupported immediate publication were removed. Organizer self-registration remains onboarding A5.2. No production verification claimed. |
| A5.1.15 | Probado PASS local | Guest ID/list reads exclude private/draft events and hidden, inactive, sold-out or out-of-window ticket types. A published event stays visible after a type's sale ends, while the public type ID/list hide it; organizer/admin can inspect it for management. Checkout's separate locked sale gate remains in force. Denied private-event reads no longer increment views. |
| A5.1.16 | Probado PASS local | Sellability checked inside inventory lock; direct hidden/draft order denied without stock change. Real concurrent price edit also passed; see additions below. |
| A5.1.17 | Probado PASS local | Standalone reserve returned 501 for buyer/admin, 401 for guest in assembled local stack; inventory stayed unchanged. CreateOrder still reserves under lock and stock race tests passed earlier. |
| A5.1.18 | PASS local | Private proof gates intent/confirmation; registered owner exception scoped to current DB link. Live guest HTTP confirmation with a synthetic 256-bit proof returned only its order; absent/wrong or expired proof returned 404. Linked historical paid and pending orders without proof were readable by their current owner but not buyer B or guest with IDs alone; mismatched payment intent was rejected and reads did not alter PostgreSQL. Unverified intent requests were rejected before provider access. Positive HTTP intent through the build-tagged loopback Stripe fake, signed webhook and actual Next.js `/success` path passed. Real provider compatibility and classification of older product data remain release gates, not local acceptance defects. |
| A5.1.19 | Probado PASS local | 256-bit proof distinct from IDs; only hash persisted; wrong order/intent proof tests pass. |
| A5.1.20 | PASS local | POST body and tab session storage avoid URL persistence; 24h guest expiry and registered historical access tested. Wrong/expired proof returns 404; signed-in historical owner can query without a proof, guest/B cannot. Actual Next.js return with fake API confirmed no proof in URL, referrer or Front log, and active proof/contact details are cleared after settlement; Gateway log test confirms path IDs/query absent. Checkout contact details now use tab session storage and old persistent values are removed. Lost-proof support guidance directs buyer to support without ID-only access; full recovery belongs to A5.4. Postdeploy telemetry/cache inspection remains a release gate. |
| A5.1.21 | Probado PASS local; production pending | Migration 18 uniquely indexes checkout attempts. Server serializes concurrent creation, binds cart/buyer/private proof/recovery capability, replays only an intact live pending order and refuses a partially expired reservation. Eight concurrent requests, SQL uniqueness, deliberate second purchase, HTTP→Gateway→mTLS→Server→PostgreSQL, fake Stripe intent, signed callbacks and database counts PASS. A separate browser-shared 256-bit recovery capability only asks Server whether a lost-tab attempt is definitively paid or its intent was confirmed canceled and every ticket expired; it never returns order/proof/intent. Pending, unknown, failed-but-retryable and absent-order states stay blocked. The isolated Worker cancellation/expiry integration, simultaneous distinct success/failure callbacks, duplicate success, two-tab Edge/reload/closed-tab recovery, and the actual Next.js `/success` page with local pending→paid API all PASS on 2026-12-12. Zero new fixture rows remained. Unknown/no-order cases require support; no timed auto-unlock or automatic second charge. Real Stripe/provider behavior and production remain unverified. |
| A5.1.22 | PASS local | Reembolso individual por boleto, importes congelados, bloqueo/invalidez selectiva del QR, avisos persistentes, acceso de invitado verificado, resultados financieros inciertos con revisión asignada y auditada, y concurrencia con operaciones de boletos. HTTP→Gateway→mTLS→Server→PostgreSQL aislado, Stripe/SES simulados, Edge y `go test -race` focal PASS. Migraciones 19–26 solo locales; monitor y alarma AWS siguen como gate productivo A5.1.25. |
| A5.1.23 | PASS local | Respuestas privadas `no-store`, errores de Front/handlers genéricos, QR ausente en listas/transferencias y contacto de checkout limitado a sesión. Registro pendiente con prueba de buzón: API genérica antes de confirmar, sin cuenta anticipada ni rol privilegiado. Worker SES de un solo intento con hash persistido, estados inciertos retenidos y eventos clasificados; pruebas PostgreSQL, HTTP integrado y Edge PASS. Gateway solo confía en proxies configurados y sanea `X-Request-ID` antes de logs; tests de abuso, respuestas, rutas y encabezados PASS. La frontera Nginx, métricas de retos y estado productivo son gates de A5.1.25. |
| A5.1.24 | PASS local | The 44 local protobuf routes match the inventory. Gateway tests their anonymous boundary and rejects alternate verbs on each public route. The isolated stack denies equivalent payment and management paths by role, and verifies admin-only customer creation, customer/ticket statistics and user list with no unintended DB changes. Legacy user/customer ticket lists, reserve, status/type writes and expiry return 501; disabled transfer returns 503; undeclared ticket-code read returns 404 for buyer and admin. `cmd/main.go` does not register the separate legacy HTTP ticket handler. Deployed ingress/binary review remains a release gate. |
| A5.1.25 | PASS local | Transporte de recuperación por Worker, migración 29, restauración sintética, compilaciones autónomas y pruebas focal e integral PASS. Preflight, respaldo actual, digests publicados, alarmas y despliegue requieren autorización independiente. |

### A5.1.01/.03/.24: isolated write/financial route matrix (2026-12-12)

`osmi-gateway/internal/server/a5_live_stack_integration_test.go` now asserts these method/path/actor outcomes through HTTP → Gateway → mTLS → separate Server → guarded PostgreSQL 18. It supplies only synthetic credentials, uses a build-tagged loopback Stripe fake, and checks database state before and after writes. Command: `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1` with the guarded environment in `A5-CONTINUIDAD.md`: **PASS (56.197s)**. This run necessarily replayed the earlier .21 cases as regression because they share the same fixture; it did not use real Stripe, SES or production. Post-test marker/migration/cleanup: `osmi-checkin-isolated-v1|18|f|0|0|0|0` for the four synthetic residue counters.

| Method and route | Allowed local result | Rejected local result | Persisted-state assertion |
| --- | --- | --- | --- |
| `POST /v1/payments` | DB administrator with empty body: 400 validation before provider | Guest 401; buyer A/B, event staff, organizer and forged-admin buyer 403 | Orders, payments and items counts unchanged. A valid administrator payment is **not yet tested**. |
| `PATCH /v1/users/{user_id}` | Buyer A own profile 200; admin updates buyer B 200 | Buyer A→B, staff→A, organizer→A: 404; inactive buyer own write denied | Stored name changed; email and staff/admin flags stayed unchanged despite mass-assignment fields. |
| `PATCH /v1/customers/{public_id}` | Admin customer update 200 | Guest 401; buyer, staff, organizer and forged-admin buyer 403 | Name changed under admin; user link, payments, inventory remained unchanged. Forged-claim row remained byte-for-byte identical. |
| `PATCH /v1/tickets/{ticket_id}` | Admin attendee update 200 | Guest 401; buyer, staff, organizer 403; admin financial `status=refunded` 403 | Attendee changed; status, QR, check-in, stock and payment counts unchanged. |
| `PATCH /v1/events/{public_id}` | Approved organizer own event and admin other event 200 | Guest 401; buyer, staff and organizer outside scope 403 | Only expected name changed; status/visibility and ticket/check-in remained. |
| `POST /v1/customers`, `/v1/events`, `/v1/categories`, `/v1/ticket-types` | Existing authorized event PATCH positive coverage; creation positives remain open | Buyer/staff/organizer beyond event scope 403 | Customer, event, category and type row counts unchanged for rejected requests. |
| `PATCH /v1/tickets/{ticket_id}/status`, `DELETE /v1/ticket-types/{id}` | None: legacy handlers unimplemented | Buyer/admin 501 | No ticket, inventory or financial mutation. |
| `POST /v1/tickets/reserve`, `/v1/tickets/expire-reservations`, transfer | None: unavailable/disabled | Existing 401/501/503 matrix remains green | No reservation or ticket change from denied routes. |
| `POST /v1/orders`, `/v1/payments/intent`, `/v1/orders/{id}/confirmation`, `/v1/webhooks/stripe` | Existing guest/linked-buyer proof and signed fake-provider paths PASS | Existing wrong/absent/expired proof and wrong intent denied | Single order, intent, ticket/job under existing .21 regression. |

This closes the identity invariant of **.03 locally**. It does not close .01/.24: remaining local gates are positive authorized creation of event/category/type and valid direct-payment behavior with a provider that cannot leave loopback, inactive organizer/staff across management aliases, and remaining equivalent method/path cases. See `a5-closure-matrix.md` for the 25-control end state and finite units. No production verification was inferred.

### A5.1 executive status (2026-12-12, local only)

The 25 original control numbers remain fixed. **9** have sufficient local PASS
for their tested scope (.02, .03, .09, .10, .11, .16, .17, .19, .21); **15** are partial;
**1** is implemented but lacks browser/API proof (.14); **0** currently have a
reproduced FAIL in the corrected local slices; **0** are blocked from local
work. The earlier .21 two-tab FAIL remains historical evidence, while its
new local service/HTTP/helper regressions pass. No control has production PASS.

Local closure still needs: (a) all remaining role×method×endpoint cases and
field minimization, including financial mutations; (b) remaining payment
authorization and historical pending-order compatibility cases outside .21;
(c) browser owner QR/transfer-recipient view before enabling any
transfer; (d) front admin tamper, catalog ID/filter visibility and full private
response/log audit; (e) trusted-proxy rate-limit fix with a reviewed Nginx
boundary; (f) legacy pending-order cutover and registration enumeration
decision. Guest recovery after lost proof remains A5.4; A5.1 must fail closed
until then and provide the support path. Do not create another charge to test.

The early security patch cannot yet be installed: final contract/build
compatibility, PR/CI and immutable pins, current production
preflight, verified backup, migration-dependency decision and separately
authorized release are outstanding. Critical old revisions remain reported as
active; this is not a current production attestation. Visual redesign and
durable guest recovery may remain outside the minimal patch; trusted-proxy
rate limiting, identity/ownership, checkout proof, QR privacy, and safe
checkout/Stripe compatibility may not be omitted merely to shrink it.

Additional findings do not renumber the 25 original controls:

| Addition | Finding | Local result | Production state |
| --- | --- | --- | --- |
| A5.1.16.a | A ticket price could change between preliminary lookup and locked reservation, causing a stale Stripe amount. | Corrected to read price/currency/tax under the lock. `TestConcurrentPriceEditUsesCommittedLockedPriceIntegration` observed the lock wait and verified committed price in order, ticket and line item: PASS. | Old revision remains active per last supplied image ID. |
| A5.1.16.b | Repeating one ticket type in order items could bypass its per-order cap. | Duplicate type rejected; isolated integration test PASS. | Old revision remains active per last supplied image ID. |
| A5.1.22.a | Public Stripe webhook body had no explicit bound before gRPC. | 4 MiB bound and HTTP 413 negative test PASS; signature check remains Server-side. | Old revision remains active per last supplied image ID. |
| A5.1.23.a | Shared caches could retain private ticket/QR responses. | Gateway `private, no-store` and catalog regression test PASS. | Not deployed. |
| A5.1.04.a | Superuser ticket detail could unnecessarily expose the buyer's current QR. | Corrected in local handler; owner gets QR, superuser gets metadata only. `TestPrivateTicketEndpointsEnforceOwnership`: PASS on 2026-12-09. | Not deployed. |
| A5.1.23.b | Event creation logged the complete request, DTO and response; login returned raw authentication errors, and user update logged a name. | These direct exposures were removed locally; customer, user, event and ticket handlers now use generic client errors for audited paths. Targeted handler tests PASS 2026-12-09. Other handlers and telemetry still need redaction audit, so .23 remains partial. | Old revisions active. |
| A5.1.23.c | Public registration's `AlreadyExists` response can reveal whether an email has an account. | No safe generic acceptance/email verification flow exists yet; retain as a known unresolved privacy control rather than disguising the response with a different error code. | Old registration behavior active. |
| A5.1.23.d | Gateway rate limiting accepted arbitrary `X-Forwarded-For`, letting a client choose a new limiter bucket. | `TRUSTED_PROXY_CIDRS` now defaults to empty and rejects malformed config at startup; only a configured direct peer permits parsing the chain from the trusted edge. Spoof, trusted-chain and malformed-header unit tests PASS. The actual Nginx peer/subnet and header replacement need read-only verification before release. | Old Gateway revision active; do not deploy a trust CIDR until Nginx origin/sanitization is verified. |
| A5.1.22.b | A signed success callback with inconsistent order metadata could mark the payment completed before checking the linked order. | Link and eligible order state are now checked before financial mutation. Guarded PostgreSQL test: invalid signature, signed wrong-order, pending failure, concurrent success and late cancellation PASS; no synthetic event rows remained. | Not deployed; full refund/late-payment reconciliation is still open. |
| A5.1.20.b | Checkout contact name/email persisted in localStorage across sessions; access logs contained resource IDs. | Contact details moved to sessionStorage and cleared after settlement; prior localStorage keys are removed on checkout load. Gateway logs only API family, not IDs or query. Actual browser return found no proof in URL/referrer/Front logs; targeted Gateway access-log test PASS. | Not deployed; verify production telemetry and cache headers at authorized release. |
| A5.1.14.a | Organizer panel substituted invented event and revenue rows when its API failed. | Removed fictitious fallback; failed organizer/event API calls show a generic error. TypeScript and Front auth suite PASS; legitimate organizer panel contract remains open because `/v1/organizers` is absent from the checked local protobuf routes. | Not deployed; keep .14 partial until contract and role navigation are verified. |
| A5.1.21.a | Two independent tabs can prepare separate orders for one cart; a cloned tab opened after preparation reuses the first order. | Front helper tests reproduced both conditions without Stripe. Needs cross-tab idempotency design and browser/DB regression; no automatic merging of legitimate separate purchases. | Not deployed; old front behavior requires separate review. |
| A5.1.20.a | Front blocked a signed-in historical owner before contacting Server if no new checkout proof existed. | Minimal Front fix permits a signed-in attempt with empty proof; live HTTP/DB test confirms only the linked current owner can read the historical order, not guest or buyer B. `npm run test:auth` and `npx tsc --noEmit` PASS. | Not deployed. |

### A5.1.14/.20/.22/.23 focused local evidence (2026-12-14)

- Front `node --test tests/admin-role-gate.test.mjs`: **PASS** with actual Next.js bound to `127.0.0.1` and a loopback API. Admin 200; missing/altered token and revoked session redirect to login; changed role and inactive admin redirect to dashboard. Server `go test ./internal/application/handlers/grpc -run '^TestGetUserChecksCurrentActiveStatus$' -count=1`: **PASS** for current active/inactive profile access. Scanner and organizer panel variants are not yet covered; the organizer-list API contract is unresolved.
- Server `go test ./internal/application/services -run '^TestHandleWebhookConcurrentSameEventIsIdempotent$' -count=1 -timeout 2m`: **PASS** on guarded `osmidb_test` (`osmi-checkin-isolated-v1`, PostgreSQL 18/PostGIS, migration `18|false`). Invalid signature and signed wrong-order event did not change the processing payment or unpaid order; pending payment_failed remained retryable; duplicate success fulfilled once; late cancel did not demote completed payment. The first compile attempt failed only because a test variable was redeclared; after renaming it the test passed. Final `evt_wrong_order_%` rows: **0**. No real Stripe or production service was contacted.
- Gateway `go test ./internal/middleware -run '^(TestLogRouteOmitsPrivateReferences|TestAccessLogDoesNotPrintPrivateURLData|TestClientAddressTrustBoundary)$' -count=1`: **PASS**. Direct spoofed X-Forwarded-For ignored; a configured trusted chain resolves the first untrusted hop; malformed header uses the peer; invalid CIDR fails. Logs omit order/ticket IDs and proof query. `go test ./internal/middleware ./internal/server -count=1`: **PASS** before the final log assertion was added.
- Front `npx tsc --noEmit`: **PASS**; `npm run test:auth`: **22/22 PASS**. `node --test tests/success-return-browser.test.mjs`: first run **FAIL** because the assertion observed the completed UI before asynchronous storage cleanup; after waiting for cleanup, **PASS**, and the extended URL/referrer/Front-log checks passed. No proof appeared there; active proof and contact storage cleared on settlement. The existing sessionStorage completed reference remains for same-tab reload until its 24-hour server expiry. No new purchase, charge or SES send occurred.
- Local findings still block a complete .14/.22/.23: organizer-list endpoint is absent from the checked protobuf contract; a provider refund event has no explicit ticket invalidation/reconciliation path; public registration still reports `AlreadyExists` for a known email. A generic frontend message does not remove API-level enumeration. Actual Nginx trust configuration and production telemetry remain authorized-release gates. No local PASS is claimed for those gaps.

### A5.1 test matrix

| Component | Negative | Integration | Concurrency | Outstanding gate |
| --- | --- | --- | --- | --- |
| Gateway | Exact public route/method allowlist across every declared protobuf HTTP route, JWT tamper/revocation, transfer gate, private no-store, oversized webhook: PASS local | HTTP identity through mTLS: PASS local | Not applicable to Gateway state; backend races below | Authenticated route×role matrix against assembled stack. |
| Server | Cross-buyer ticket/customer/user, organizer writes, expiry, order/intent mismatch: PASS local | Buyer DB link, owner-only QR after transfer and paid checkout service paths: PASS local | Transfer and webhook/fulfillment races: PASS local | Full HTTP→gRPC→DB matrix and all equivalent handlers. |
| Protobuf | No direct runtime authorization; new fields and POST confirmation contract generated | Go builds with local generated contract: PASS local | Not applicable | Review committed version compatibility across exact Gateway/Server/Front builds and CI. |
| Front | Generic API error and server-backed admin code implemented; TypeScript and 21 auth/checkout/confirmation tests: PASS local | Browser login, guest Stripe return, owner QR and admin tamper: PENDING | Same-tab, cloned-tab, independent-tab and double-click helper tests PASS with injected lock; real browser still pending | Verify Web Locks in a browser and assembled UI/API flow without a production charge; safely resolve stranded terminal attempts. |
| PostgreSQL 18/PostGIS isolated | Guest proof hash, hidden inventory, cross-owner/old QR denial: PASS local | Registered historical owner after proof expiry, recipient gets rotated QR, paid-order state: PASS local | Migration 18 unique attempt index, eight concurrent order replays, partial expiry, price edit row lock, transfer, payment/expiry and duplicate webhook tests: PASS local | Confirm current production schema and pending legacy checkouts via read-only preflight before any release. |

### 2026-12-10 continuity and one integrated unit

- The first live-stack run on 2026-12-09 finished **FAIL** although its authorization assertions passed: test teardown selected the synthetic ticket by a code that did not match its type fixture, then hit a foreign-key constraint. The guarded local database `osmidb_test` (127.0.0.1:55440, migration 17, clean, marker `osmi-checkin-isolated-v1`) retained 1 ticket, 1 type, 1 event, 1 organizer and 4 synthetic A5 users/customer profiles from prior runs. No production data is involved; those older rows were **not deleted** in this unit.
- The teardown now selects tickets through the uniquely named synthetic ticket type, then deletes the fixture in one transaction. The opt-in test starts Server with minimal synthetic environment variables and binds gRPC and health to `127.0.0.1`; the Server defaults remain unchanged when bind-host variables are absent.
- `TestA5RegistrationAuthorizationLiveStackIntegration` was rerun once against the isolated PostgreSQL 18/PostGIS cluster and a newly compiled local Server binary: **PASS** on 2026-12-10. It exercised public registration with attempted admin role, two customer profiles persisted, login, owner QR read, cross-buyer/anonymous denial, read-only ticket state, own/cross-buyer profile, customer-list denial under forged admin claims, and inactive-user denial. A read-only recount after the run was unchanged at 1/1/1/1/4/4, confirming the new fixture cleaned up. This covers a subset of .01/.03/.04/.06, not the complete matrix or production.
- At the earlier continuity review, Windows Firewall events on 2026-12-09 at 20:02 showed a rule added and later modified for `a5-server-test.exe`; the two inbound allow rules were then enabled on Public/Any. The old process was not running, and the newer loopback binary had no matching rule. The owner later authorized disabling the two old rules; the result is recorded below. The logs do not establish why the Codex UI displayed “This content can't be shown.”
- Next integrated slice: staff from event A versus event B, approved organizer and superuser across the declared HTTP routes, then browser/Stripe simulated return and legacy order compatibility. Keep all 25 statuses and production status as above.

### 2026-12-10 read-route matrix and firewall correction

- Owner-approved Windows Firewall change: disabled only the two inbound Public/Any allow rules for the obsolete `a5-server-test.exe` (TCP `23F879C3-3DD8-4B12-9A9A-85CE30824D83`, UDP `DAA3829E-B7A3-42B5-B927-3F4C6E1E682E`). Both read back `Enabled=False`; Defender Firewall and all other rules were untouched. No process/service used the old binary. This does not establish the cause of the earlier Codex UI interruptions.
- Extended `TestA5RegistrationAuthorizationLiveStackIntegration` with five synthetic registered actors (buyer A/B, staff A, approved organizer A, admin), guest, two events and 26 exact private GET method/path/role cases. Scanner discovery and ticket detail assert event scope and QR privacy. Server gRPC/health and Gateway HTTP use loopback; mTLS and guarded PostgreSQL 18/PostGIS stay enabled. **PASS** on 2026-12-10; no Stripe/SES calls or real QR consumption. The first expanded run failed on test-only assumptions about an older synthetic admin-visible event and an empty QR field; a later run hit the active 10/s rate limit (HTTP 429). Both test assumptions were corrected without disabling middleware; final suite passed. The fixture recount returned to its prior `4` A5 users, `1` A5 event and `0` event-staff rows.
- Reproduce in Gateway with the existing loopback Server test binary and guarded DB: `GOWORK=<local osmi-protobuf/go.work> GOPROXY=off OSMI_A5_SERVER_BINARY=<local a5-server-loopback-test.exe> OSMI_TEST_DATABASE_URL=postgres://osmi@127.0.0.1:55440/osmidb_test?sslmode=disable go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1 -v`. On PowerShell, set those four environment variables individually before `go test`.
- Next: complete write and payment method×route×role cases, credential validation/check-in through the assembled stack, then Front/Stripe simulated return. A5.1 stays partial and production remains on previously reported revisions.

### 2026-12-10 rejected-write matrix

- Added 23 negative HTTP method/path/role cases to the same isolated live-stack test: ticket/customer/event PATCH, standalone reserve, disabled transfer and reservation expiry for guest, buyer, event staff, organizer and admin where appropriate. Asserted ticket status/QR/check-in, event name/status and ticket-type stock unchanged before/after. Final `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1`: **PASS** with loopback and guarded database. No allowed write, payment, SES or real QR consumption was exercised.
- The first run of this slice failed only the three expiry expectations: the active gRPC handler returns HTTP 501 for authenticated actors, not 403. The standalone service's admin guard is currently unreachable through that route. The test now requires 501 and unchanged state; do not treat this as proof that a future implementation is authorized. Admin ticket PATCH with `status=refunded` returned 403.
- Still required: positive authorized management operations with before/after assertions, HTTP scanner validation/check-in with signed synthetic credentials, payment/Stripe simulation, equivalent endpoint coverage and final role matrix. No production changes were made.

### 2026-12-10 allowed-operation and scanner matrix

- Extended the same guarded, loopback-only `TestA5RegistrationAuthorizationLiveStackIntegration` with six registered synthetic actors: buyers A/B, staff A/B, verified organizer A and administrator. The final `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1` completed **PASS** in 34.263 s. It used real Gateway HTTP, mTLS to the local Server and PostgreSQL 18/PostGIS. An initial organizer PATCH failed because the fixture had approval but not verification; the fixture now satisfies both. A guest-confirmation expectation was corrected from 403 to the handler's deliberate 404 for absent/wrong proof. These were test-fixture/expectation failures; the final run passed without changing production code or weakening the checks.
- Buyer A read its own synthetic signed QR without changing the ticket; buyer B and guest were denied. Staff A, verified organizer A and admin could Validate the QR; buyer, guest and event-B staff could not. Full `row_to_json` snapshots showed Validate and rejected Check-in did not write to the ticket. Staff A's first Check-in produced exactly one persisted access audit (`validation_count=1`, actor, timestamp, method and location); a repeated Check-in returned `ALREADY_CHECKED_IN`, and a later Validate also saw that state. Neither changed the persisted row again or inventory. This is a sequential HTTP check; the earlier isolated concurrency tests remain separate evidence.
- Organizer A PATCHed only event A and admin PATCHed event B; the DB showed only the expected names changing, with status/visibility and the checked-in ticket intact. The previous buyer/staff/cross-event denials still passed. A synthetic post-transfer DB fixture established a rotated QR: the old credential failed live Validate/Check-in, the recipient read the current QR and the former owner got 404; the ticket row stayed unchanged. This test seeded post-transfer state directly; it does not claim that the disabled HTTP transfer route executed.
- A synthetic guest order with a random 256-bit proof and stored SHA-256 hash was confirmed over HTTP only with the correct proof. Missing/wrong proof returned 404 without purchase details. Order row and payment count remained unchanged; no Stripe request, charge, email or real ticket was made. Read-only recount after the PASS: `osmidb_test`, guard `osmi-checkin-isolated-v1`, 4 pre-existing A5 users, 1 pre-existing A5 event, 0 event-staff, 0 synthetic guest orders and 0 A5 payment providers. The prior isolated fixtures were retained.
- The HTTP expiry route is currently unavailable (501). The separate `cmd/worker/main.go` runs reservation maintenance every five minutes and calls the PostgreSQL repository directly after reconciling expired Stripe intents; the code contains no caller of that HTTP route. Production worker state and possible external clients were not inspected. Retain the route disabled pending a deliberate contract decision, and never infer that 501 proves the real worker runs.
- `rate_limit.go` unconditionally trusts `X-Forwarded-For`; no Nginx proxy configuration was available in these five local repositories. A coordinated trusted-proxy fix and test are pending. The 10/s, burst-20 middleware remained active during this matrix. No firewall, production service or deployment was changed.

### 2026-12-10 order, intent, historical and Front continuation

- The guarded HTTP→Gateway→mTLS→Server→PostgreSQL test now covers a synthetic linked historical order without checkout proof: its current buyer receives confirmation (200); buyer B receives 404 and a guest receives 401. A payment intent from a different order cannot confirm it. Missing/wrong proof on a guest intent is denied before provider access; the child Server has a synthetic `sk_test` placeholder and no valid Stripe credentials. A staff assignment revoked while its JWT remained valid loses Validate, Check-in and scanner event discovery. Complete test: **PASS**, `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1`, 33.489 s. Post-test read-only guarded DB recount: 4 old A5 users, 1 old A5 event, 0 staff assignments, 0 new guest/historical orders and 0 A5 payment providers. No production or Stripe call.
- Earlier isolated service test `TestIntentCreationAndExpiryRaceIntegration` already exercised a Stripe stub: two concurrent intent requests plus expiry yielded one stub creation, one payment row and one reserved ticket. It was not rerun because Server payment code did not change. Full HTTP positive intent needs an injectable test provider; the existing live-stack binary intentionally cannot make a real Stripe call. Do not claim this path PASS end to end yet.
- The Front had a real compatibility gap: `confirmationReference` refused any historical order without a proof even for a signed-in owner. The helper and success page now allow an authenticated attempt with an empty proof; Server still verifies current DB ownership and the order/intent pair. Guest ID-only access stays closed. `npm run test:auth`: **18/18 PASS**; `npx tsc --noEmit`: **PASS**. These are helper/type checks, not a browser Stripe-return test.
- The original separate-tab test found two independent orders for one cart: **FAIL before the A5.1.21 correction**. The local correction is migration 18 plus Server attempt serialization, proof and payload binding, and Front cross-tab coordination. The regression has now passed with one order/ticket under eight concurrent service calls and one order/ticket in an assembled HTTP→Gateway→mTLS→Server→PostgreSQL replay. Direct duplicate SQL hit `orders_checkout_attempt_id_key`; wrong proof/request and terminal/expired/partial reservations were rejected. A new attempt with identical cart was accepted. Front `npm run test:auth` passed 21/21 and `npx tsc --noEmit` passed. Actual Edge browser Web Locks, reload, deliberate second attempt after simulated verified completion, failed intent retry and tab closure also passed in a synthetic localhost page; full Front Stripe return remains pending. No real charge, Stripe, SES or production data was used.

### A5.1.21 local correction, 2026-12-10

- Before: each tab used its own `sessionStorage`; only `public_uuid` was unique in `billing.orders`. Two independent tabs could reserve two orders for one intended checkout.
- Contract: `CreateOrderRequest.checkout_attempt_id` is UUIDv4 and `checkout_proof` is a random 256-bit base64url secret. Only the proof hash is persisted. The same attempt must replay with the same proof and normalized buyer/cart fingerprint. Distinct attempt IDs permit deliberate additional purchases.
- Durable DB gate: `osmi-db/migrations/000018_checkout_attempt_idempotency.up.sql` adds a partial unique index on `metadata->>'checkout_attempt_id'`; existing historical orders have no value and remain valid. A transaction advisory lock serializes attempts before stock reservation. Replays require a pending order/payment and the full expected ticket quantity in live reserved state.
- Browser gate: Web Locks serialize preparation across tabs; a shared localStorage marker contains no proof or payment secret. The initiating tab keeps its proof in sessionStorage. Independent tabs are blocked while one pending attempt exists, and a verified completed purchase releases the marker. If cross-tab storage/locking is unavailable, checkout fails closed. A stranded or terminal but unconfirmed attempt needs a safe status/recovery flow before browser acceptance; it must never be silently discarded based only on elapsed client time.
- Isolated evidence: Server `TestCheckoutAttemptConcurrentReplayIntegration`, `TestCheckoutAttemptUniqueIndexIntegration`, `TestCheckoutAttemptRejectsPartialReservationIntegration` PASS with PostgreSQL 18/PostGIS `osmidb_test`, schema 18 and test marker `osmi-checkin-isolated-v1`; Gateway `TestA5RegistrationAuthorizationLiveStackIntegration` PASS with a build-tagged local Server binary and loopback Stripe fake: pending confirmation, duplicate failed callback, two successful callbacks, paid confirmation, guest proof expiry, authenticated replay and exact DB counts. The fake is excluded from ordinary Server builds and refuses a non-isolated DB or non-loopback provider. Its child also routes external HTTP(S) through a closed loopback proxy. Fixture cleanup readback: `osmidb_test|osmi-checkin-isolated-v1|18|0 checkout orders|0 fake events|0 fake providers`. Front 21/21 helper tests and TypeScript PASS. Existing Stripe-stub concurrency and expiry regressions PASS.
- Real browser evidence: `node --test tests/checkout-browser.test.mjs` **PASS** in Edge headless with a test HTTP server and DevTools bound to `127.0.0.1`. Two independent tabs yielded exactly one order/intent; loser received no private proof. Reload reused the same reference. After the test simulated an already verified completion, an identical cart created a new order deliberately. A synthetic intent failure left that second order in the initiating tab, and retry did not create another order. Closing that tab left a fresh tab safely blocked without proof or a third order. This is a browser behavior test against a synthetic API, not a real Stripe return. A repetition inside the restricted shell timed out before Edge startup and was not counted; repeating it with approved local execution passed 1/1 in 13.5 s. Cleanup verification: zero `osmi-a5-browser-*` profiles and zero associated Edge processes. No firewall rule or production change.
- Injection boundary: the fake Stripe adapter lives only in `cmd/a5_isolated_stripe.go` under explicit Go build tag `a5_isolated_stripe`. `go list` confirmed normal builds exclude it and tagged builds include it; the production Dockerfile has no such tag. Its startup guard parses and requires exactly `postgres://osmi@127.0.0.1:55440/osmidb_test?sslmode=disable` with no password or extra query parameter and a loopback fake provider URL. A negative startup test with a `host=` override was rejected before any DB/provider connection; the full isolated stack passed again with the strict guard.
- Remaining A5.1.21 gate: safe recovery of an abandoned/terminal attempt after its owner tab closes, based on server-verified state rather than a client timer; canceled intent and concurrently arriving distinct callbacks; actual Front Stripe return and final no-duplicate proof across those transitions. The blocked fresh tab is safe but is an availability limitation, so .21 remains PARCIAL. Legacy pending orders without a proof remain inaccessible to a guest by ID alone and need a cutover decision. No actual Stripe charge was made; fake results cannot prove provider-side charge semantics.

Build the isolated fake Server binary only with `go build -tags=a5_isolated_stripe -o <local-test-binary> ./cmd` from `osmi-server`, using local `go.work`; set `OSMI_A5_FAKE_STRIPE_BINARY=1`, `OSMI_A5_SERVER_BINARY=<local-test-binary>` and the guarded `OSMI_TEST_DATABASE_URL` for the Gateway test. Never use that tag for a release. The ordinary `go build ./cmd` excludes the fake file.

The 24-hour proof is a short-lived checkout capability, not long-term guest
recovery. Stripe can still complete and persist payment/tickets after a browser
loses it; the guest cannot see that order through identifiers alone. A5.4 must
provide verified recovery. Orders already linked to an active buyer can be
read by that buyer even if the historical order has no proof or its proof has
expired. No email-only ownership inference is permitted. Any pre-cutover
unlinked pending order or unsettled Stripe intent without a proof is a release
STOP condition requiring case-by-case reconciliation, not a forced migration.

### Diff and dependency review for an early A5.1 patch

The five isolated WIP branches contain A5.1 changes. `git diff --check` with
CRLF-aware whitespace reported no patch whitespace error in the staged
A5.1.21 slice on 2026-12-10. The file-level diff inventory and
selected implementation hunks found these dependency boundaries; a complete
line-by-line review of every modified and untracked file remains a release
gate:

| Component | Essential to close the confirmed A5.1 exposure | Secondary work to split or explicitly justify |
| --- | --- | --- |
| Protobuf | POST confirmation with private proof; intent proof; owner-only QR field; generated Go/Gateway bindings together | Local `go.work` is only for tests and must not ship. |
| Gateway | Exact public route allowlist, validated identity, private no-store, transfer gate default closed, bounded Stripe webhook | No general Compose or routing refactor. |
| Server | DB-backed owner/role checks, proof validation, disabled standalone reserve, sellability/locked price, transfer QR rotation, safe responses | Registration profile creation and guest account reconciliation code share this worktree; separate and review against A5.2 foundation before an early patch. |
| Front | Private checkout proof, safe Stripe return, server-backed admin gate, scanner permission, generic API errors | Login/register/dashboard visual changes and Hero/Footer belong to account/panel work; keep out of a minimal security patch unless a functional dependency is demonstrated. |
| DB | Migration 18 is required before the new Server to enforce one order per checkout attempt under concurrent requests; it adds a partial unique index and leaves historical orders without an attempt ID unchanged. | Migration 17 for guest/account email uniqueness belongs to the registration foundation; decide its separate release dependency before any A5.1 patch. |

No PR, approved CI result, immutable release digest or current production
preflight exists for these local edits. A minimal early release must first be
split into reviewed commits, build all four interdependent components, run
negative and checkout integration tests against those exact commits, verify a
current backup and pending legacy payments, and obtain independent production
authorization. The WIP branches are not an installable patch.

### Declared HTTP/gRPC route and authority inventory

Derived from every `google.api.http` route in the local protobuf contract and
the unified Server handler. `Public` means no JWT at Gateway; the Server
still checks the named proof or signature. The Gateway anonymous table covers
all 44 routes; the live-stack matrix covers the sensitive owner, role, legacy,
payment and management paths. The remaining local role/verb cases for .01 are
listed in the closure matrix. The separate legacy HTTP ticket handler exists
in source but has no `cmd/main.go` registration; confirm deployed ingress and
binary wiring in the authorized release review.

| Method | Path | Required local authority or state |
| --- | --- | --- |
| POST | `/v1/payments/intent` | Public; guest proof or active linked order owner |
| POST | `/v1/payments` | Superuser; legacy direct payment route |
| POST | `/v1/webhooks/stripe` | Public; Stripe signature in Server; dedicated HTTP handler |
| GET | `/v1/health` | JWT under current Gateway allowlist; `/health` direct probe is public |
| POST | `/v1/orders` | Public guest or signed-in buyer; sellable stock checked under lock |
| POST | `/v1/checkout-attempts/release-check` | Public; separate 256-bit recovery capability returns only a terminal-safe boolean; unknown/pending/no-order fail closed |
| POST | `/v1/orders/{order_id}/confirmation` | Public; guest proof or active linked owner; exact Stripe intent checked |
| POST | `/v1/auth/login` | Public credentials |
| POST | `/v1/auth/logout` | Authenticated session |
| POST | `/v1/auth/refresh` | Public endpoint with valid refresh credential |
| POST | `/v1/users` | Public registration, fixed customer role |
| GET | `/v1/users/{user_id}` | Same active user or superuser |
| PATCH | `/v1/users/{user_id}` | Same active user or superuser; limited profile fields |
| DELETE | `/v1/users/{user_id}` | Unimplemented |
| GET | `/v1/users` | Superuser |
| POST | `/v1/customers` | Superuser |
| GET | `/v1/customers/{public_id}` | Active linked owner or superuser |
| PATCH | `/v1/customers/{public_id}` | Superuser |
| GET | `/v1/customers` | Superuser |
| GET | `/v1/customers/stats` | Superuser |
| GET | `/v1/customers/{public_id}/tickets` | Authenticated then unimplemented |
| POST | `/v1/events` | Approved organizer or superuser |
| GET | `/v1/events/{public_id}` | Public visible event or authorized manager |
| GET | `/v1/events` | Public visible list; organizer filter requires authorization |
| PATCH | `/v1/events/{public_id}` | Approved event manager or superuser |
| POST | `/v1/categories` | Approved event manager or superuser |
| GET | `/v1/events/{public_id}/categories` | Public visible event or manager |
| POST | `/v1/ticket-types` | Approved event manager or superuser |
| GET | `/v1/ticket-types/{id}` | Public visible active type or manager; sale window/status is enforced at checkout |
| GET | `/v1/ticket-types` | Public event-scoped list with `event_id`; unscoped list requires superuser |
| PATCH | `/v1/ticket-types/{id}` | Unimplemented |
| DELETE | `/v1/ticket-types/{id}` | Unimplemented |
| GET | `/v1/check-in/events` | Active authorized scanner/operator |
| POST | `/v1/tickets/validate` | Active staff/operator scoped to event; read-only |
| POST | `/v1/tickets/reserve` | Unimplemented; order checkout is reserve path |
| POST | `/v1/tickets/check-in` | Active staff/operator scoped to event; atomic consumption |
| POST | `/v1/tickets/{ticket_id}/transfer` | Owner and eligible recipient; Gateway disabled by default |
| GET | `/v1/tickets` | Active buyer, DB-linked own customer; no QR in list |
| GET | `/v1/users/{user_id}/tickets` | Authenticated then unimplemented |
| PATCH | `/v1/tickets/{ticket_id}/status` | Unimplemented |
| PATCH | `/v1/tickets/{ticket_id}` | Superuser; no financial status change |
| GET | `/v1/tickets/{id}` | Active owner or superuser for metadata; QR only to owner |
| GET | `/v1/tickets/stats/{event_id}` | Superuser |
| POST | `/v1/tickets/expire-reservations` | Superuser |

This is an implementation inventory, not a completed HTTP test matrix. Test
precedence between static and variable routes such as `/v1/customers/stats`
and `/v1/tickets/validate`, and verify no legacy path bypasses the Gateway.
Missing HTTP negative cases keep .01 and .24 **partial**.

### A5.1.21 final local acceptance unit (2026-12-12)

- Continuity commits from the preceding unit were pushed before further work: Server `38308a97111e7485145760ba583a5d21e1cd5fe8`, Front `cb2975277cc77b692f3246bd397aa537a0a1f918`. The remote WIP heads matched then. This unit's code and documentation require their own commits and remote verification.
- Server and protobuf add a distinct recovery key to CreateOrder and `POST /v1/checkout-attempts/release-check`. Only its SHA-256 hash is retained on the order. The check returns a single boolean after locking the order; it rejects a wrong key, absent order, active/unknown intent, failed but reusable intent, expired timestamp alone, or expiry without provider-confirmed cancellation. A paid and completed order or a fully expired order after a confirmed cancellation can release the browser marker. No order, proof, payment secret, buyer data or Stripe ID is returned. This is a deliberate fail-closed availability tradeoff: uncertain/no-order attempts go to support, not a timed auto-unlock.
- `go test ./cmd/worker -run '^TestWorkerCancelsBeforeReleasingInventoryIntegration$' -count=1 -v` **PASS** against PostgreSQL 18/PostGIS `osmidb_test` at `127.0.0.1:55440` (marker `osmi-checkin-isolated-v1`, migration `18|false`). The Worker fake confirms `canceled`: it records `cancelled_at`, expires the ticket, releases inventory, and the Server allows a new attempt. Fake `processing`: cancellation is unconfirmed, reservation remains, and the Server denies release. Both subtests and fixture cleanup passed.
- `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1` **PASS** after extending the synthetic signed webhook sequence with **simultaneous distinct** success and late failure callbacks, then repeating success. The guarded HTTP→Gateway→mTLS→Server→PostgreSQL path ended with exactly one order `completed|paid`, one payment, one sold ticket, one email job and three distinct audit events. The late failure did not regress the payment. The first run in this unit used an incorrect local test-binary path and did not start Server; the corrected run passed. A new synthetic audit event initially escaped the fixture cleanup; the cleanup was fixed, the single event was removed only after confirming the guarded test database, and a repeat PASS left zero new checkout orders, test providers and late events.
- `npm run test:auth` **22/22 PASS** and `npx tsc --noEmit` **PASS** after the checkout-flow change. `node --test tests/checkout-browser.test.mjs` **PASS** in Edge on loopback: two tabs, reload, deliberate new purchase, intent retry, closed owner tab, denied pending recovery and server-approved terminal recovery. The shared marker contains no private checkout proof. `node --test tests/success-return-browser.test.mjs` **PASS** against the actual Next.js `/success` page with a loopback pending→paid API, without loading Stripe: it sent the guest proof, retained it while pending, removed the URL query, confirmed paid, then saved the completed reference and cleared the shared marker. Three isolated confirmation checks occurred; no new order, payment or SES send was made.
- Normal `go list -f '{{join .GoFiles ","}}' ./cmd` returned only `main.go`; `cmd/a5_isolated_stripe.go` has the explicit build tag, while the production Dockerfile builds without that tag. The fake requires the exact guarded local database URL and a loopback provider. This prevents accidental inclusion in the current normal build, subject to final CI review of any changed build workflow.
- Post-test readback: marker `osmi-checkin-isolated-v1`, schema `18|false`, zero new checkout fixture orders, zero Worker test providers, zero late callback events, and zero temporary Edge profiles. No production, real Stripe, AWS, SES, firewall rule or external network service was changed. **A5.1.21 is PASS locally for the isolated acceptance scenarios, not a production PASS.** Real Stripe acceptance and the cutover of older pending orders remain release gates; guest recovery after lost private proof belongs to A5.4.

### A5.1.01/.24 residual route unit (2026-12-12)

- Exact local contract comparison: **44 unique `google.api.http` method/path operations**, **44 documented**, **0 missing**, **0 extra**. Staff assignments and organizer approval have no separate public REST operation in this contract; Server obtains their effective state from PostgreSQL. `cmd/main.go` registers only the separate `/health` HTTP listener, not the legacy ticket HTTP handler; the isolated listener binds to `127.0.0.1`.
- `go test ./internal/server -run '^TestPublicRouteWrongMethodsRemainPrivate$' -count=1` **PASS** in Gateway. Every public path with an alternate HTTP verb returned 401 without a JWT. The existing 44-route anonymous boundary test remains a regression.
- `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1` **PASS final (68.742 s)** with the guarded local Server, Gateway mTLS, PostgreSQL 18/PostGIS and loopback fake provider. New cases: buyer/staff/organizer denied customer statistics and ticket statistics (403); administrator allowed (200); buyer denied user list, administrator allowed; administrator created one unlinked synthetic customer, category and ticket type for event B with exact owner/count/stock and unchanged financial state. Twelve alternate method/path cases returned 404/405/501 and left ticket, event, inventory, financial and management snapshots unchanged. An undeclared ticket-code read returned 404 for buyer and administrator. Existing protected payment, owner, scanner, status and disabled legacy cases remained PASS.
- The first run with the ticket-code case was **FAIL because the test expected 501 while the actual absent route returned 404**. This was a fixture expectation, not an observed unauthorized read. The guard and cleanup were checked, the expectation was corrected, and the full affected test passed. Final guarded DB readback: `osmidb_test|osmi-checkin-isolated-v1|18|false|0|0|0|0` for managed events, categories, types and the new synthetic customer. No general cleanup or production operation occurred.
- **A5.1.24 is PASS local** for equivalent and legacy routes. **A5.1.01 remains partial** for the finite role/verb cases listed in `a5-closure-matrix.md`; production ingress and image verification are a separate release gate. No product code, Front design, protobuf contract or DB migration changed in this unit.

### A5.1.01 residual role and method closure (2026-12-12)

- The guarded live HTTP→Gateway→mTLS→Server→PostgreSQL 18/PostGIS test, now with a disposable Redis 7.4 bound to `127.0.0.1:56379`, **PASS (80.042 s)**. It covers published catalogue reads by guests, restricted unscoped type/private-status reads, health, logout, refresh, unavailable DeleteUser/type PATCH routes, and the existing buyer/staff/organizer/admin write matrix. Authenticated synthetic logout returned success, its exact token was subsequently denied, and a separate token for the same buyer remained valid. An access token was denied as a refresh credential; a separately signed synthetic refresh credential produced a usable access token. No real customer or provider was involved.
- The test snapshots event business fields, ticket type, orders, tickets, stock, and management/financial row counts before and after the read/denial cases. The public event detail read increments `view_count` once. Initial test expectations for unscoped guest types were corrected to the observed 401 after a FAIL; the final regression passed. The event read itself exposed a real defect: it called generic `EventRepository.Update` on a stale event, rewriting business fields and failing to increment `view_count`. Server now uses a single atomic counter update. `TestGetEventRecordsViewWithoutRewritingEvent` PASS; no migration.
- Refresh previously accepted a signed access token as a refresh credential. Server now requires `token_type=refresh`; `TestRefreshTokenRequiresRefreshCredential` PASS. Front does not currently call `/v1/auth/refresh`; issuance of a production refresh credential is outside this route-matrix unit. Logout previously dereferenced a nil Redis client if Server started without one; it now fails cleanly (`TestLogoutWithoutRevocationStoreFailsCleanly` PASS). Gateway previously permitted private access when started without a Redis URL; `NewServer` now requires a connected revocation store. Its existing runtime check returns 503 if Redis becomes unavailable, rather than accepting a potentially revoked token. These changes require a Redis configuration preflight before any authorized release.
- Gateway `go test ./internal/server ./internal/middleware -run '^(TestPublicRouteWrongMethodsRemainPrivate|Test.*Auth.*|Test.*Token.*)$' -count=1` PASS. Server targeted service tests for event view, refresh and missing revocation store PASS. Post-test readback: `osmidb_test|osmi-checkin-isolated-v1|18|false|0|0|0|0` (synthetic events, categories, ticket types and admin-created customer). No production, real payment, SES, firewall or visual Front change.
- **A5.1.01 is PASS local**. Combined with .24, the finite local route/method matrix is closed. Deployed ingress, Redis wiring and exact image revisions remain release gates. Current 25-control count: **12 PASS local, 12 partial, 1 implemented without sufficient proof (.14), 0 known FAIL or blocked**. Three technical closure units remain in `a5-closure-matrix.md`: owner/catalogue, checkout/privacy and release preparation. A5.1 overall is still open.

### A5.1 owner, catalogue and disabled-operation closure (2026-12-14)

- Guarded PostgreSQL 18/PostGIS `osmidb_test` (`osmi-checkin-isolated-v1`, migration `18|false`), local HTTP Gateway, mTLS Server, loopback Redis and fake Stripe only. Final `TestA5RegistrationAuthorizationLiveStackIntegration` **PASS (91.661 s)**. The new assertions cover denied private-event detail/list without view increments; legitimate organizer/admin private detail; owner-scoped ticket list after transfer with page, status, event and manipulated customer filters; sold ticket type visible while sale open; closed-sale type hidden by public ID/list but inspectable by manager; published event still visible; admin-only customer search by email/public ID and credential-free profile responses. The tests compare ticket/order/type/event state before and after reads. Final readback: `osmidb_test|osmi-checkin-isolated-v1|18|false|0|0|0|0` for synthetic users, events, ticket types and orders created in the last 15 minutes.
- Found and corrected three local defects: `GetEvent` registered a view before its private-event authorization; `ListTickets` silently ignored `event_id` (now resolves the public event ID while keeping customer ownership derived from the active account); public type ID/list displayed types outside their sale window or without stock even though checkout rejected them. No protobuf or DB migration changed. A fourth defect appeared in the admin profile search: `CustomerService.ListCustomers` ignored email/public-ID filters, returning broad results. The first focused integrated run was **FAIL (16 profiles)**; the service now maps both to existing repository filters, and the final full run passed for exact one-profile searches and denied buyer/staff/organizer searches.
- One earlier integration run timed out while an auxiliary `psql` command was pending; the reason for that pause was not established. The failed fixture was identified by its unique synthetic UUID in guarded `osmidb_test`: 6 users, 6 linked customers, 5 events and 3 ticket types. Only those exact rows and their synthetic dependents were removed in one transaction; follow-up counts were zero for that UUID, while older synthetic records remained. The same affected integration then passed in 98.098 s before the catalogue/profile additions. No general database cleanup occurred.
- Existing PASS regressions retained: atomic transfer and QR rotation, authorized attendee update, denied generic paid/refunded status, inactive staff and role-scoped Validate/Check-in with one audit under repeat/concurrency, 501 legacy status/reserve/expiry aliases, and the reservation worker's fake-provider cancellation-before-release test. Current code has no registered CancelTicket/RefundTicket public handler. Their service methods and the otherwise active `TicketHandler.ExpireReservations` must not be wired without a new review; the registered gRPC handler currently returns 501 for expiry.
- **Current 25-control state: 19 PASS local, 5 partial (.18/.20/.22/.23/.25), 1 implemented without sufficient proof (.14), 0 current FAIL or blocked.** A5.1 overall remains open. Two technical units remain in `a5-closure-matrix.md`: checkout/privacy closure including .14, then release preparation .25. Production ingress, actual worker process, role configuration, Redis, image revisions and compatibility remain independent authorized release gates.
- Optional future usability/scalability findings outside this security closure: the admin customer filters for phone, tax ID, company and date are accepted by the API but not fully mapped by `CustomerService`; event-scoped ticket-type listing does not currently apply its page/page_size. They did not grant a buyer access or alter purchase eligibility in these tests. Do not silently rely on those filters for admin workflows; handle them in a separate reviewed change.

### Estado vigente tras la unidad de privacidad, 2026-12-14

La sección anterior conserva el corte histórico de 19 PASS. El estado vigente de los 25 controles es **20 PASS local, 5 PARCIAL (.14, .18, .22, .23 y .25), 0 implementados sin prueba y 0 FAIL actuales**. El detalle de las pruebas de esta unidad está en `A5.1.14/.20/.22/.23 focused local evidence` y el requisito exacto restante por control en `a5-closure-matrix.md`. A5.1 global permanece abierto. El estado productivo no se verificó ni modificó en esta unidad.

**Actualización .18:** el caso HTTP→Gateway→mTLS→Server→PostgreSQL de pedido histórico pendiente sin prueba nueva pasó en el stack aislado (`go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1 -timeout 4m`, **PASS 96.377 s**). Propietario enlazado 200 pendiente; comprador B 404; invitado con IDs 401; la orden conservó su estado. Lectura final `osmidb_test|osmi-checkin-isolated-v1|18|false|0` pedidos `a5-historical-%` nuevos. Redis temporal ligado a loopback se retiró. **Estado más reciente: 21 PASS local y 4 PARCIAL (.14/.22/.23/.25).**

**Continuación 2026-12-15, A5.1.23:** la revisión de handlers gRPC activos halló cinco respuestas que devolvían `err.Error()` de servicio/repositorio al cliente. Se sustituyeron por mensajes estables en categorías, tipos de boleto, creación de pago y validación de evento. `go test ./internal/application/handlers/grpc -count=1` PASS; `TestCategoryRepositoryFailureDoesNotReachAPIResponse` con fallo sintético que contiene un host privado PASS; `git diff --check` PASS. El servicio heredado `internal/application/services/services.go` no está registrado por `cmd/main.go`, por lo que sus logs no se tocaron en este parche. .23 sigue PARCIAL por enumeración de cuentas, auditoría residual de respuestas/logs y frontera Nginx. La revisión confirmó además que `/v1/organizers` no figura en el contrato protobuf local aunque el Front lo consulta: .14 sigue PARCIAL. El webhook no tiene rama explícita de reembolso y `PaymentRepository.MarkAsRefunded` es stub: .22 sigue PARCIAL. **Conteo: 21 PASS local y 4 PARCIAL (.14/.22/.23/.25); A5.1 global abierto.**

**Continuación 2026-12-15, A5.1.14:** se añadió una ruta de solo lectura `GET /v1/organizers/me` a protobuf, Server, Gateway y Front. Server toma el usuario activo actual, consulta exclusivamente perfiles enlazados a su ID interno y filtra con `CanCreateEvents()`; no confía en el rol del JWT ni en un `user_id` de la URL. La prueba de servicio cambió aprobación `approved→pending→rejected` y desactivó usuario: PASS. El recorrido aislado HTTP→Gateway→mTLS→Server→PostgreSQL 18/PostGIS pasó en **99.049 s**: invitado 401, comprador sin perfiles, organizador aprobado con su propio ID, pendiente/rechazado sin perfiles; no se alteró producción. El proxy Next.js comprobó aprobado, revocado, inactivo, token alterado y ausencia de sesión; `npx tsc --noEmit` y `node --test tests/admin-role-gate.test.mjs` PASS. Gateway `PrivateNoStore` incluye el endpoint, prueba PASS. Redis temporal de loopback fue retirado tras verificar su identidad. **.14 permanece PARCIAL:** falta comprobar el contenido real del panel porque `EventResponse` no expone varios campos que el Front supone, usa nombres JSON camelCase y actualmente fija `TicketsSold=0`; `/v1/organizers` de registro sigue ausente. El total se mantiene en **21 PASS local y 4 PARCIAL**.

**Cierre local posterior de A5.1.14 (2026-12-15):** `EventResponse.status` se añadió al final del contrato protobuf; Server calcula `TicketsSold` mediante una sola consulta agregada para la página de eventos sobre boletos `sold`/`checked_in`, excluyendo `refunded` y `cancelled`. El Front usa nombres JSON reales (`publicId`, `startDate`, `imageUrl`, `ticketsSold`), muestra «boletos vigentes» y deja ingresos como «No disponibles» porque el contrato no entrega ingresos netos. El detalle de evento dejó de inventar ciudad, modalidad, gratuidad y finanzas; edición restringida a campos admitidos por `PATCH`. Se retiraron botón de borrado sin acción, enlace `/editar` inexistente y opción de publicación inmediata que `CreateEventRequest` no admite. `go test` de paquetes Server modificados PASS; integración HTTP→Gateway→mTLS→Server→PostgreSQL sintético PASS **95.999 s**, con estado `published` y dos boletos vigentes; `osmidb_test|osmi-checkin-isolated-v1|18|false|0` tras limpieza. `npx tsc --noEmit`, `node --test tests/admin-role-gate.test.mjs` y Edge real `tests/organizer-panel-browser.test.mjs` PASS (**26.319 s**): render de datos reales, navegación al detalle y revocación. Un intento anterior del test Edge quedó FAIL solo por bloqueo temporal de su perfil durante limpieza; se corrigió con reintentos acotados y el test pasó. Redis temporal fue retirado. **Estado vigente: 22 PASS local, 3 PARCIAL (.22/.23/.25).** El registro propio de organizador, todavía sin contrato, se clasifica en onboarding A5.2; no abre acceso a gestión sin aprobación.

**Cambio de regla A5.1.22 (2026-12-16):** el flujo principal debe conservar selección e importe por boleto desde la solicitud; los reembolsos parciales externos sin boleto verificable son excepciones manuales. Ver `a5-refund-design.md`. Las migraciones 19/20 y código de webhook son WIP locales, no prueba aprobada ni liberación. Fueron aplicadas solamente a `osmidb_test` tras guard de marcador y versión; el último estado conocido es migración `20|false`. La prueba del modelo anterior aún no se adaptó y no se cuenta como PASS. **A5.1.22 permanece PARCIAL** y bloquea .25 y despliegue. Los 22 PASS previos no cambian.

**Evidencia focalizada .22 posterior:** `TestOrderChargesLockedPriceIntegration` y `TestConcurrentPriceEditUsesCommittedLockedPriceIntegration` PASS en `osmidb_test` con la instantánea de centavos (`2500` por boleto y total `2500`, política `checkout-zero-fees-v1`). `TestHandleWebhookConcurrentSameEventIsIdempotent` PASS tras adaptar su tramo de reembolso externo: con el flujo desactivado por defecto no cambia la contabilidad; activado solo en el fixture registra el importe confirmado, conserva el QR y deja `processed_at` vacío en la excepción. `TestRefundReconcilesOnlySelectedTicketIntegration` PASS: dos boletos sintéticos de MXN 10, selección de uno, hold bloquea su check-in, dos callbacks simultáneos del refund vinculado revocan solo ese boleto y producen una auditoría, el otro permite check-in; un segundo refund externo queda en `review_required` sin seleccionar el boleto restante. Regresión focalizada adicional de credenciales/check-in PASS. Guardia final `osmidb_test|osmi-checkin-isolated-v1|20|false`; cero pedidos/refunds/solicitudes sintéticos de esta prueba. Estos PASS son parciales del control; faltan API/Front, ejecución Stripe simulada, concurrencia integral, resolución manual y alertas.

**Compatibilidad checkout de .22:** al guardar instantáneas por boleto, los fixtures de compra borran sus propias instantáneas antes de eliminar el boleto. Las cuatro pruebas aisladas de repetición/índice/orden parcial de checkout y propiedad de pedido (`TestCheckoutAttempt*Integration`, `TestOrderCustomerOwnershipIntegration`) PASS tras ese cambio; ninguna compra real o pago fue ejecutado.

**Defensa ante fallo de refund .22:** `refund.failed` vinculado conserva el hold y deja el caso en `review_required`; un evento duplicado no duplica auditoría ni se marca como totalmente conciliado. `TestRefundReconcilesOnlySelectedTicketIntegration` PASS local. La liberación posterior del hold exige un flujo manual autorizado y evidencia financiera, aún pendiente.

**Solicitud/hold focalizados .22:** `TestGuestTicketRefundRequestUsesPrivateProofAndExactPriceIntegration` PASS en `osmidb_test`: el ID de orden solo, boleto ajeno y selección duplicada se rechazan; dos solicitudes simultáneas del mismo boleto producen una sola solicitud, folio público y monto calculado por Server (1000 centavos). `requested` y `approved` mantienen QR activo; solo superusuario activo puede aprobar y `BeginProcessing` crea el hold y la clave estable antes de cualquier llamada al proveedor. Un segundo inicio devuelve la misma clave; desactivar al administrador impide otro inicio. No existe aún ruta pública ni operación de Stripe: este PASS es interno y no cierra .22.

**Unidad A5.1.22 verificada 2026-12-17:** las cinco ramas WIP conservaron sus commits remotos anteriores; el trabajo nuevo sigue local hasta su commit. `osmidb_test` se verificó por nombre/marcador y migró aditivamente de 20 a 21 y 22, `dirty=false`. `TestGuestTicketRefundRequestUsesPrivateProofAndExactPriceIntegration` PASS: folio sin prueba no revela datos, superusuario activo consulta/aprueba/rechaza, rechazo libera el claim sin bloquear QR, dos solicitudes simultáneas crean solo una, timeout simulado conserva hold y cero filas de refund inventadas, reintento usa la misma clave, pending conserva hold y success concilia pedido/pago/boleto. Un evento terminado por horario o estado y una fecha de fin original ya pasada impiden solicitud voluntaria; completar el evento después de aprobar impide comenzar el procesamiento. `TestOrderChargesLockedPriceIntegration`, `TestConcurrentPriceEditUsesCommittedLockedPriceIntegration` y `TestRefundReconcilesOnlySelectedTicketIntegration` PASS focalizados. Gateway route/auth y no-store PASS; protobuf regenerado y handlers compilan, pero el flag del Server permanece apagado por defecto. La migración 22 agrega una propuesta de tarifas inactiva; `TestProposedPricingCannotBeEnabledWithoutTaxAndCardApprovalIntegration` PASS. **A5.1.22 sigue PARCIAL:** faltan cotización/tarifas efectivas, Front, procesamiento expuesto, adaptador real validado, resolución manual y alertas, notificaciones e integración HTTP/navegador. Estado de controles: 22 PASS local, 3 PARCIAL (.22/.23/.25), sin cambios productivos.

**Cambio de inventario A5.1.22 (2026-12-17):** se añadió la quinta ruta nueva `/v1/refund-eligible-tickets`. `ListEligible` devuelve solo boletos públicos e importe congelado de la cuenta activa o del invitado con prueba vigente; no expone QR ni IDs internos, pagina de 1 a 100 y excluye boletos reclamados. Prueba aislada PASS: ID de orden solo y lista anónima rechazados, opción propia con 1000 centavos, evento terminado sin devolución voluntaria y solicitud activa excluida. Gateway allowlist/no-store PASS; Server handlers compilan. Front de comprador y panel administrativo existente tienen UI mínima protegida por `NEXT_PUBLIC_OSMI_TICKET_REFUNDS_ENABLED=true`; `npx tsc --noEmit` PASS, **navegador pendiente**. Al incorporar cinco rutas al contrato, los PASS previos de .01 y .24 para las 44 rutas antiguas siguen conservados como regresión, pero esos dos controles vuelven a **PARCIAL** hasta probar las rutas nuevas en HTTP→Gateway→mTLS→Server. Conteo vigente: **20 PASS local, 5 PARCIAL (.01/.22/.23/.24/.25)**. No se activó el flag ni se tocó producción.

**Adaptador Stripe aislado .22:** `go test ./internal/infrastructure/payment -run '^TestStripeRefundAdapterUsesPersistedIdentityAndNeverCallsNetwork$' -count=1 -v` PASS; backend en memoria, sin red, comprobó PaymentIntent, centavos, folio, clave de idempotencia estable y propagación de fallo. `go test ./internal/application/services -run '^TestGuestTicketRefundRequestUsesPrivateProofAndExactPriceIntegration$' -count=1 -v` PASS con `OSMI_TEST_DATABASE_URL=postgres://osmi@127.0.0.1:55440/osmidb_test?sslmode=disable`; sin la variable el test fue SKIP y no cuenta. El handler `/process` compila y el Front typecheck pasa, pero falta integración HTTP/navegador, cola administrativa, resolución manual y aviso de casos atascados. **.22 continúa PARCIAL; .01/.24 tampoco se cierran con estas pruebas.**

**Cierre de rutas .01/.24 tras ampliar el contrato (2026-12-17):** `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1 -timeout 5m` PASS (94.785 s) con `osmidb_test` migración 22, Redis temporal solo en loopback y Server compilado con `a5_isolated_stripe`. El caso añadió seis rutas de refund al recorrido HTTP→Gateway→mTLS→Server→PostgreSQL: ID de pedido sin prueba denegado, invitado verificado ve un boleto propio de 1000 centavos, cuenta ajena no lo ve, staff/organizador no aprueban, administrador activo rechaza y el QR sigue vigente, nueva solicitud se aprueba, comprador no procesa, administrador sí llama una sola vez al proveedor falso y reconcilia exactamente un boleto/ledger/auditoría. GET equivalentes no se exponen, administrador desactivado no consulta ni procesa y un segundo Server sin flag responde 503. El primer intento de esta ampliación fue FAIL por esperar 401 en lugar del 404 privado correcto; se corrigió la aserción y la regresión final pasó. Guardia posterior: `osmidb_test|osmi-checkin-isolated-v1|22|f|0` pedidos sintéticos y `0` solicitudes/refunds residuales. Redis temporal se retiró. **.01 y .24 recuperan PASS local; total 22 PASS y 3 PARCIAL (.22/.23/.25).** .22 todavía no es PASS ni está en producción.

**Navegador de .22:** `node --test tests/refund-browser.test.mjs` en osmi-front PASS (15.885 s) con Edge, Next y API sintética en `127.0.0.1`: selección del boleto propio por ID público, importe solo de lectura, una solicitud, consulta/aprobación en el panel existente y una respuesta de proveedor 503 sin reintento automático. El primer intento FAIL fue una aserción del test que confundía `aria-label` con texto visible; se corrigió sin cambiar producto y el test final pasó. El test no usa Stripe ni clientes reales. A5.1.22 sigue PARCIAL por operaciones de excepción, alertas, seguimiento de invitado, notificaciones y concurrencia restante.

**Unidad adicional A5.1.22 (bandeja, 2026-12-18):** se conservaron y respaldaron en GitHub los commits previos de rutas y navegador. El nuevo `ListTicketRefundQueue` usa administrador activo y paginación; diferencia solicitudes abiertas de refunds externos sin solicitud, sin revelar QR/contactos. PASS local: `TestGuestTicketRefundRequestUsesPrivateProofAndExactPriceIntegration` con excepción sintética; `TestA5RegistrationAuthorizationLiveStackIntegration` con anónimo/staff denegados y admin autorizado vía HTTP→Gateway→mTLS→Server→PostgreSQL; Edge `node --test tests/refund-browser.test.mjs` con bandeja visible; `npx tsc --noEmit`. La DB guardada quedó en migración 22, `dirty=false`, con 0 solicitudes/refunds/pedidos sintéticos después. A5.1.22 sigue PARCIAL: no existe resolución manual verificada, alerta/responsable, notificación ni seguimiento de invitado después de caducar la prueba. A5.1.23 y .25 siguen PARCIAL; total 22 PASS local y 3 PARCIAL. Producción sin cambios.

**Seguimiento privado A5.1.22 (2026-12-18):** la respuesta de estado protegida por la misma comprobación de propiedad expone solo estado y fecha de las últimas 100 transiciones auditadas, sin notas internas ni datos del proveedor. PASS local: `TestGuestTicketRefundRequestUsesPrivateProofAndExactPriceIntegration` verificó `requested → rejected` en PostgreSQL aislado; compilación de handlers Server, `npx tsc --noEmit` y `node --test tests/refund-browser.test.mjs` PASS. Aún no existe entrega de avisos ni recuperación verificada del invitado después de 24 horas. A5.1.22 sigue PARCIAL y el total permanece **22 PASS local / 3 PARCIAL**.

**Avisos y acceso de invitados A5.1.22 (unidad local posterior):** la migración aditiva 23, aplicada únicamente a `osmidb_test` con marcador `osmi-checkin-isolated-v1`, registra un aviso por transición auditada. La prueba focal `TestGuestTicketRefundRequestUsesPrivateProofAndExactPriceIntegration` PASS (4.938 s, repetida tras la protección de rebotes) comprobó dos avisos sin QR ni referencia Stripe, aceptación y timeout incierto sin reenvío automático, Delivery SES repetido sin duplicar, prueba privada de 24 horas vencida, respuesta genérica para folio/correo incorrectos, código temporal incorrecto/vencido/usado, token limitado a una solicitud/30 minutos/20 lecturas, límite de envíos e intentos, y supresión tras rebote permanente. El navegador Edge local `node --test tests/refund-browser.test.mjs` PASS (18.215 s) comprobó que folio/correo no muestran boletos y que el token no aparece en la URL; los intentos previos fallaron por un selector que incluía el formulario de navegación y por interactuar durante la hidratación de React. Se corrigió únicamente la prueba. Gateway allowlist PASS, paquetes Server/email/handlers compilaron y pasaron; `npx tsc --noEmit` PASS. La función sigue apagada por defecto y no hubo SES real. **.22 permanece PARCIAL**: falta resolución auditable de resultados financieros fallidos/inciertos con responsable y alerta, concurrencia con check-in/transferencia y regresión final de contratos/stack. Total sin cambios: **22 PASS local, 3 PARCIAL (.22/.23/.25)**.
