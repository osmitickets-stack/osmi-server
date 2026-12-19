# A5.1.22 — Reembolsos vinculados a boletos (diseño en curso)

Estado: **WIP local, no autorizado para producción**. Esta regla sustituye la decisión anterior de tratar todos los reembolsos parciales como casos manuales. No implica activar tarifas ni devolver dinero real.

## Hechos del sistema actual

- Cada boleto tiene `ticketing.tickets.public_uuid` estable, `order_id`, `ticket_type_id`, propietario actual y precio final `NUMERIC(12,2)`; el QR está asociado al boleto. Una orden puede tener varios boletos y un único PaymentIntent.
- `billing.orders` almacena subtotal, impuestos, cargo de servicio, descuento y total en `NUMERIC(15,2)`. `billing.order_items` agrupa boletos por tipo. Hoy el checkout acepta MXN y fija cargos/descuentos de orden en cero. El código WIP ya toma el monto de Stripe de `round(total_amount*100)::bigint` persistido, pero otras entidades Go aún usan `float64`; la activación de tarifas requiere revisar todos esos cálculos.
- `billing.refunds` ya conserva pago, orden, importe, estado e ID del proveedor, pero no una solicitud pública ni la asignación económica por boleto. El contrato protobuf no expone solicitudes de reembolso. El repositorio de refund existente no representa todavía el flujo por boleto.
- La transferencia cambia el propietario del boleto, pero conserva su pedido y pago de origen. Un QR transferido se rota; check-in y validación requieren un boleto vigente. Un reembolso debe comprobar por separado pagador, dueño actual y solicitante.
- Las migraciones locales 19/20 (solo en `osmidb_test`) añadieron unicidad de `provider_refund_id`, estado de conciliación, solicitudes, selección de boletos, instantáneas monetarias y holds. El código WIP implementa solo la conciliación selectiva y el bloqueo de QR; **aún no cumple** el flujo completo de solicitud/aprobación/proveedor/interfaz y no debe promoverse ni tomarse como PASS.

## Invariantes del flujo objetivo

1. La solicitud tiene UUID/folio público propio y filas de boletos seleccionados por UUID público. Server resuelve IDs internos, comprueba propiedad/autorización, orden, pago, estado y precio; Front no envía un importe decisivo.
2. El importe atribuible a cada boleto se fija al comprar, en centavos/NUMERIC y con versión de política. Las tarifas propuestas (10 %, MXN 7 por boleto, MXN 7 por pago) quedan **desactivadas**. Base, IVA, reparto de cargos de transacción, promociones, redondeo, costos reales y responsabilidad requieren decisión comercial/jurídica; no se aplican retroactivamente.
3. `requested` no bloquea el QR. Solo el paso autorizado a `processing`, con la selección y monto congelados, crea un bloqueo transaccional para los boletos elegidos. Validate, Check-in y Transfer deben observar ese bloqueo. Si el proveedor falla, se reconcilia primero el resultado financiero; no se libera el QR por un error de red ambiguo.
4. Stripe se llama con clave de idempotencia derivada de la solicitud persistida. El registro `processing` y la clave se guardan antes de llamar; tras timeout se consulta o reintenta la misma operación, nunca se crea otra devolución ciega. `refund.created`/`updated`/`failed` se asocian por ID de reembolso/PaymentIntent/solicitud y solo marcan el evento procesado después del efecto transaccional obligatorio.
5. En `succeeded`, únicamente los boletos asociados pasan a `refunded`, sus QR dejan de validar y el inventario se ajusta según estado/evento. Los demás boletos, transferidos o no, permanecen intactos. La revocación conserva el historial de check-in/transferencia y la evidencia financiera.
6. Un reembolso externo sin solicitud/boletos verificables entra a una excepción persistente `review_required` con responsable, antigüedad visible y procedimiento auditable. No se adivina por importe. La revisión manual permite asociar boletos concretos y cerrar el caso con decisión registrada.
7. El total reembolsado del pago nunca supera lo cobrado; solicitudes concurrentes sobre un mismo boleto se serializan con bloqueo y restricciones. Los históricos sin desglose fiable se derivan a revisión, sin recalcular precios ya pagados.

## Estados y autorización

Solicitud: `requested → approved/rejected → processing → succeeded/failed/review_required`. Un rechazo deja el QR intacto. Aprobación y resolución manual requieren rol financiero autorizado y auditoría. La cuenta compradora puede pedir y consultar solo solicitudes propias; un invitado necesita una prueba de titularidad independiente del ID de pedido y del ID de Stripe. Una cuenta registrada posterior no adquiere automáticamente el pedido invitado. La devolución al método original se hace solo mediante Stripe tras habilitar el flujo bajo revisión legal.

El estado técnico del boleto actual (`reserved`, `sold`, `checked_in`, `refunded`, etc.) permanece. Un bloqueo de reembolso es separado del estado del boleto para permitir despliegue aditivo y evitar que una solicitud pendiente lo invalide. La operación de check-in debe serializarse con la activación del bloqueo sobre la misma fila de boleto.

## Compatibilidad y alcance de migraciones

- Mantener las migraciones 19 y 20 WIP como base de unicidad, excepción, solicitud, selección de boletos, instantánea inmutable y auditoría. Ya se aplicaron solo a `osmidb_test`; cualquier ajuste posterior debe ir en una migración nueva. No cambiar migraciones 1–18.
- La instantánea debe cuadrar exactamente con `orders.total_amount` para pedidos nuevos. En pedidos históricos sin desglose íntegro, bloquear automatización y permitir revisión autorizada.
- No sumar ni restar automáticamente cargos propuestos al checkout actual. Antes de activar nuevas tarifas se aprobará versión de política, propietario económico, IVA y asignación por boleto/orden/transacción.
- Protobuf agregará métodos y mensajes nuevos sin renumerar campos existentes; Gateway y Front consumirán IDs públicos y respuestas privadas `no-store`.

## Pruebas de cierre pendientes

Progreso focalizado: la instantánea de centavos para compras nuevas y la conciliación selectiva con dos boletos pasan en PostgreSQL aislado; una devolución externa firmada se registra como excepción sin escoger QR; la repetición del éxito vinculado no duplica auditoría; el hold impide check-in. La capacidad sigue comprometida tras el refund hasta una decisión de reventa por evento, para evitar reventa insegura. Estos resultados no prueban aún el flujo completo comprador→aprobación→Stripe.

Un `refund.failed` vinculado pasa a `review_required` y conserva el hold; la sola llegada del webhook no autoriza reabrir el QR. El evento permanece sin conciliación completa hasta verificar por separado el resultado financiero. La repetición del fallo no añade otra auditoría. Falta implementar la resolución manual autorizada que libere el hold únicamente después de esa comprobación.

La solicitud interna ya toma UUID públicos y la prueba de comprador existente, calcula los centavos desde `ticket_price_snapshots` y usa un claim único por boleto. Dos solicitudes concurrentes del mismo invitado generan una sola fila; aprobación administrativa no bloquea QR; el inicio de procesamiento guarda hold y clave estable. Todavía no se expone este flujo por protobuf/Gateway/Front ni se invoca Stripe. La prueba privada de invitados caduca; los pedidos históricos sin prueba/instantánea requieren revisión asistida, no acceso por identificador.

PostgreSQL 18/PostGIS `osmidb_test` con marcador, Stripe simulado, HTTP→Gateway→mTLS→Server y navegador: compra con varios boletos y un PaymentIntent; selección válida e inválida por propietario; invitado con prueba; aprobación/rechazo; check-in y transferencia concurrentes; timeout y reintento de Stripe con misma clave; parcial y total, sucesivos, repetidos y desordenados; externo sin asociación; boleto usado/transferido/evento cancelado/terminado; importes exactos, descuentos/cortesías e históricos; QR/inventario/pagos/auditoría antes y después. No usar Stripe ni clientes reales.

## Puertas de producción

No iniciar liberación hasta que .22 y .23 tengan PASS local y .25 revise compatibilidad de cinco repositorios, CI, migraciones 19+, backups, contrato Stripe real solo en lectura, alertas de excepciones, feature flag, imagen inmutable, orden de despliegue y reversión que no rehabilite QR reembolsados. Autorización independiente para cualquier cambio productivo.

## Implementación focalizada hasta 2026-12-17

La migración 21 captura `event_ends_at_at_sale` y `event_timezone_at_sale` en nuevas instantáneas. Una devolución voluntaria ordinaria requiere evento publicado/en vivo/agotado, horario vigente **actual y al comprar**, boleto vendido y no transferido; Server vuelve a comprobar al comenzar procesamiento. Una edición posterior de la fecha no habilita un reembolso voluntario cuyo fin original ya pasó. `timestamptz` representa el instante; la zona horaria guardada sirve para explicar la fecha local. Eventos históricos sin fecha de venta verificada no son elegibles para automatización. Reclamaciones por cancelación, incumplimiento o error siguen requiriendo un canal de revisión, sin inferir su resultado legal.

La migración 22 guarda la propuesta comercial **desactivada** y su puerta fiscal/contractual; ver `a5-pricing-design.md`. Los importes de checkout actuales siguen sin nuevas comisiones. El código WIP usa centavos enteros del precio bloqueado para sumar la orden y mantiene el DTO legado hasta una integración total de la cotización.

La prueba aislada del ejecutor simulado confirma timeout sin asiento inventado ni desbloqueo, reintento con la misma clave, estado `pending` con hold y éxito confirmado con liquidación e invalidación selectiva. Stripe elimina claves idempotentes de API v1 tras al menos 24 horas; por eso el ejecutor corta el reintento automático a las 23 horas y exige conciliación manual del estado real después. Esta regla debe complementarse con alerta, responsable y resolución auditada antes de activar el flujo. [Referencia Stripe](https://docs.stripe.com/api/idempotent_requests).

Los RPC y el allowlist HTTP WIP exponen solicitud/consulta/aprobación/rechazo en el contrato; el Server los mantiene no disponibles sin `OSMI_TICKET_REFUNDS_ENABLED=true`. Falta la gestión de proceso/excepción, adaptador de proveedor para producción, notificación, Front y pruebas HTTP→Gateway→mTLS→Server→DB/navegador. Las migraciones 21/22 se aplicaron solo a `osmidb_test`; no hay autorización de activación o despliegue.

## Consulta privada e interfaz WIP

`ListRefundEligibleTickets` exige cuenta activa o prueba privada vigente del pedido invitado. Devuelve solo UUID públicos e importes en centavos de instantáneas pagadas; omite QR, pedidos ajenos y boletos con solicitud activa. El Front comprador calcula solo la presentación del importe y envía IDs públicos, nunca un monto decisivo. La vista del administrador se incrusta en el panel existente y exige la autorización real del Server. Ambas interfaces están ocultas por un flag público desactivado por defecto; el Server también mantiene su flag apagado. TypeScript y pruebas focalizadas de Server/Gateway pasaron, pero falta navegador e integración HTTP completa.

La prueba privada de compra invitada vence a las 24 horas y el Front de confirmación la borra al finalizar. Por ello, una persona invitada no tiene todavía seguimiento autónomo prolongado del reembolso. El folio por sí solo no debe conceder acceso. Antes de activar el flujo, implementar un medio verificable de seguimiento o una recuperación asistida que no exponga pedidos ni QR. El panel admin WIP permite consultar por folio y aprobar/rechazar, pero aún no ofrece bandeja de solicitudes, ejecución ni excepciones; sin eso no hay seguimiento operativo suficiente.

La segunda unidad WIP conecta `ProcessTicketRefund` al adaptador de Stripe únicamente bajo el flag del Server. Una prueba con backend Stripe en memoria, sin HTTP, verificó que el adaptador transmite el PaymentIntent, los centavos, el folio y la clave persistida; dos llamadas conservan la misma clave y un fallo de transporte se propaga. La prueba integrada de PostgreSQL `TestGuestTicketRefundRequestUsesPrivateProofAndExactPriceIntegration` volvió a pasar en `osmidb_test` (migración 22). Esto **no** prueba aún el recorrido HTTP completo ni habilita reembolsos reales. El proveedor simulado está restringido a archivos `_test.go` o a un binario de prueba con el build tag `a5_isolated_stripe` y guardas de base local/loopback; los builds ordinarios usan el adaptador Stripe real solo cuando se habilita el flag, que permanece apagado.

La regresión posterior HTTP→Gateway→mTLS→Server→PostgreSQL sí pasó para las seis rutas con una compra y refund sintéticos, incluido rechazo sin hold, reenvío de solicitud tras rechazo, autorización por rol, éxito del proveedor falso y un asiento/QR/auditoría selectivos. Un segundo Server sin flag devolvió 503. El navegador Edge local (`node --test tests/refund-browser.test.mjs` en Front) pasó con API simulada: comprador selecciona un ID público y no envía importes, administrador consulta/aprueba, y una respuesta de proveedor incierta muestra conciliación sin segundo POST. El primer intento del navegador falló por buscar una etiqueta accesible como texto visible; la aserción corregida pasó. Estas pruebas **no** cubren todavía cola administrativa, resolución manual, avisos, seguimiento del invitado tras 24 horas ni concurrencia refund/check-in/transfer en el recorrido completo.
