# A5.1.22 — propuesta de tarifas, desactivada

Estado: diseño y migración WIP locales. **Ninguna tarifa nueva se cobra o anuncia aún.** El checkout mantiene `checkout-zero-fees-v1`. La fila `proposed-2026-12-v1` de la migración 22 conserva 1000 puntos básicos sobre el precio nominal del boleto, MXN 700 centavos de emisión por boleto y MXN 700 centavos propuestos por tarjeta por boleto; `enabled=false`, `card_fee_approved=false` y `tax_treatment=undetermined`. La base impide habilitar esa fila sin tratamiento y tasa fiscal explícitos y sin aprobación del cargo de tarjeta.

## Regla de cálculo requerida antes de activar

Server debe calcular en centavos sobre el precio nominal persistido bajo el bloqueo de inventario. Cada boleto conservará base del organizador, comisión OSMI, emisión, eventual cargo de tarjeta, impuestos, descuentos, total atribuido y versión. La suma de boletos y cargos debe igualar pedido y PaymentIntent; una reanudación o webhook no puede cobrar de nuevo. La oferta pública y la confirmación previa al pago deben mostrar el mismo total. Las instantáneas históricas no deben recalcularse.

El checkout actual ya lee el precio bloqueado como centavos y suma la orden en entero antes de persistir su DTO legado. Esa corrección pasó las pruebas focalizadas de precio concurrente. **Esto no implementa todavía el cálculo de las tarifas propuestas ni la cotización pública.** La tabla de políticas permanece inerte hasta conectar el cálculo autoritativo al checkout y a Front con pruebas de regresión.

## Decisiones pendientes que impiden cobrar

- Determinar si 10 % y emisión incluyen IVA, si se agrega aparte, quién factura y cómo se redondea cada concepto.
- Confirmar con asesoría contractual y de pagos si el cargo por tarjeta es admisible. Es propuesta comercial de OSMI, distinta del costo real de Stripe; no se presenta ni cobra hasta la aprobación.
- Fijar asignación de descuentos, cortesías, promociones, costos del procesador y obligaciones con organizadores antes de activar la política. Los cargos no recuperados no se descuentan automáticamente de una devolución legalmente exigible al consumidor.
- Definir tratamiento de cancelación, cambio sustancial, no celebración y compensaciones aplicables con revisión jurídica. No inferir que todo boleto usado o todo evento concluido elimina reclamaciones.

Los [lineamientos de PROFECO publicados en el DOF el 19 de febrero de 2026](https://www.dof.gob.mx/nota_detalle.php?codigo=5780490&fecha=19/02/2026) se refieren a conciertos masivos de más de 20 000 asistentes y exigen informar el precio total antes de adquirir, sin agregar cargos al momento de comprar; las obligaciones generales de información al consumidor también se revisarán para los demás eventos. El sistema no marcará la propuesta como lista para dinero real solo por tener un registro de configuración.

## Activación y reversión

La activación requiere decisión fiscal/contractual, cotización Front/Server coherente, migración y contrato compatibles, pruebas de pago/reembolso aisladas, CI, respaldo y autorización productiva independiente. Si una activación falla, se deshabilita la versión para nuevas compras, se preservan las instantáneas de pedidos ya creados y se concilian los pagos sin recalcularlos. No se cambia retroactivamente el precio de una compra.
