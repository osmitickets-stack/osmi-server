# A3: recuperacion controlada del correo transaccional

Estado: propuesta y pruebas aisladas. Este documento no autoriza cambios en
produccion, recepciones de la DLQ ni envios SES. A2 ya opera; PR #13 contiene
su fuente y debe integrarse antes del cambio A3 de Server.

## Evidencia y alcance

- El outbox guarda un job por orden pagada y un intento por llamada. El Worker
  usa un solo intento del SDK por llamada SES y los eventos SNS/SQS se aplican
  de forma idempotente. Las pruebas previas de rebote/queja y A2 no se repiten.
- El 3 de diciembre se comprobaron dos archivos privados de CloudShell con
  eventos `Send` y `Delivery` sin `osmi_attempt_id` valido. No vincularlos a
  compras, no reinyectarlos y no modificar boletos con ellos. Un tercero del
  conteo aproximado inicial no se identifico; su destino no esta demostrado.
- La cola principal tenia `0` visibles/en vuelo/diferidos, visibilidad de 90 s,
  retencion de 14 dias y `maxReceiveCount=5` hacia la DLQ. La DLQ mostraba
  aproximadamente `3` visibles al inicio, `2` en una consulta posterior,
  visibilidad de 30 s y retencion de 14 dias. Estos conteos son aproximados
  y no prueban la identidad ni caducidad del tercer mensaje. En AWS Console,
  seleccionar `us-east-1` > SQS > Queues > cola principal o DLQ > Details y
  Monitoring para consultar configuracion, conteos y edad; no usar Poll for
  messages sobre la DLQ productiva.
- Descarga cada archivo con CloudShell **Actions > Download file** introduciendo
  su ruta completa. Verifica SHA-256 localmente, guarda copias cifradas con
  acceso restringido y conserva los originales. No abras el JSON en una
  consola compartida ni lo adjuntes a un PR o ticket.

| Archivo privado en CloudShell | SHA-256 esperado |
| --- | --- |
| `/home/cloudshell-user/osmi-a3-dlq-copia-20261203T022533Z.json` | `e857b6393c6d46595e8458a744d6e61db6ce23a83521f08089b4c503f6dd4c64` |
| `/home/cloudshell-user/osmi-a3-dlq-copia-extra-20261203T023057Z-1.json` | `cac9d8e0bc420a7380bc0bfc6077fd29ea820a26351cfde6277a2b99c862a3a5` |

## Estados y garantias

| Situacion | Estado | Accion automatica |
| --- | --- | --- |
| Preparacion antes de llamar SES | `preparing` | Si vence la lease, nuevo intento con espera y limite. |
| SES rechaza explicitamente por cuota (`TooManyRequestsException`) | `retrying` o `exhausted` | Reintento limitado: cinco intentos normales, espera de 1/2/4/8 minutos. |
| Error local antes de la llamada SES | `retrying` o `exhausted` | Mismo limite. |
| SES rechaza definitivamente | `rejected` | Ninguno; revision humana. |
| Timeout, error ambiguo, perdida de ACK o caida tras iniciar llamada | `acceptance_unknown` | Ninguno; esperar evidencia y reconciliar. |
| SES confirma ID o llega feedback rastreable | `accepted`, `delivered`, etc. | Actualizacion idempotente del intento y job. |

La transaccion de PostgreSQL no puede ser atomica con la aceptacion de SES.
Una caida entre `BeginSend` y la llamada SES deja un estado indistinguible de
una aceptacion perdida. Retener ese caso evita un reenvio automatico, pero
puede demorar un boleto legitimo. No se promete cero duplicados ni entrega
exactamente una vez: un operador solo puede autorizar un reenvio cuando tenga
prueba independiente suficiente de que no se acepto, o aceptar explicitamente
el riesgo residual. SES/SNS/SQS y el buzon tampoco garantizan que todos los
eventos lleguen a tiempo. La aplicacion mantiene la orden y el boleto pagados.

## Deteccion y reconciliacion

El monitor de EC2 cuenta `acceptance_unknown` junto a `exhausted` y `rejected`
en `UndeliveredJobs`. La alarma `osmi-email-undelivered-jobs` se activa con al
menos uno durante un periodo de 60 segundos y avisa por el tema SNS ya
confirmado. `PipelineHealthy` tambien detecta parada del monitor o Worker.
La alarma permanece activa hasta resolver los jobs retenidos.

Para cada aviso: consultar solo metadatos del job y del intento (ID, estado,
numero, fecha, codigo de error, `ses_message_id`) y confirmar orden pagada y
boleto persistente. Buscar eventos rastreables por `osmi_attempt_id` en la
cola, logs y copias autorizadas sin imprimir datos personales. Un feedback
`Send`, `Delivery`, `Bounce` o `Complaint` valido reconcilia automaticamente
por el procesador normal. Si hay una copia privada de DLQ de ese intento,
validar cuenta, region, ARN origen/destino, SHA-256 de archivo y cuerpo, MD5
SQS, destinatario y MessageId. `email-dlq-recover` hace preflight de solo
lectura por defecto. Con aprobacion separada `--apply` aplica **solo** el
evento elegido y audita su hash en la misma transaccion; nunca mueve, borra o
reenvia un mensaje SQS.

Si no hay evidencia suficiente, mantener `acceptance_unknown` y avisar al
equipo de soporte para resolver la entrega del boleto por un canal autorizado,
verificando la identidad del comprador. No volver a cobrar ni crear boletos.
La ausencia de feedback o de correo en el buzon no prueba que SES no acepto.
Toda liberacion excepcional para reenvio requiere un procedimiento aparte,
prueba registrada y aprobacion concreta para ese job; este PR no incorpora
una liberacion generica ni un reenvio automatico de estados inciertos.

## Despliegue futuro y reversion (requiere otra autorizacion)

1. Integrar PR #13, PR de migracion 16 y PR del Worker en ese orden, con CI
   verde y sin cambios ajenos. La fusion en `main` publica una imagen de GHCR
   por SHA; el despliegue EC2 es manual y requiere otra autorizacion.
   Registrar digest e ID del Worker actual, IDs de los demas contenedores,
   hashes del monitor y de la plantilla, version limpia de migraciones,
   conteos por estado y configuracion de las siete alarmas. No repetir
   compras ni pruebas de reputacion.
2. Antes de modificar `osmidb`, obtener una copia logica **actual** con
   `pg_dump -Fc` hacia un destino privado elegido y comprobado por el
   operador; no inventar una ruta ni sobrescribir respaldos previos.
   Verificar salida, tamano, SHA-256, listado con `pg_restore --list` y
   restauracion en PostgreSQL 18 aislado. Confirmar ademas snapshot cifrado
   y privado del volumen que contiene `/opt/osmi/postgres`; un archivo
   guardado solo en ese volumen no protege contra su perdida. Si falta
   capacidad, destino o verificacion, detener el despliegue.
3. Aplicar migracion 16 una vez desde imagen de migracion fijada por digest,
   solo si `schema_migrations` muestra version 15 limpia. Verificar version
   16 limpia, constraints, indices y tabla de
   auditoria. Mantener sus datos y la migracion si se revierte el Worker.
4. **Antes de activar el nuevo Worker**, actualizar el monitor de EC2 para
   contar `acceptance_unknown` y comprobar `UndeliveredJobs` en una base
   aislada. Conservar copia y hash del script anterior. Para corregir la
   descripcion de la alarma, revisar un change set de CloudFormation que
   cambie solo `AlarmDescription`; no tocar SNS, SQS, IAM ni umbrales.
5. Fijar la imagen del nuevo Worker por digest. Preflight de jobs `sending`:
   el Worker anterior puede reclamar leases vencidas; evitar solapamiento.
   Sustituir solo `osmi-email-worker` y verificar salud, una sola instancia,
   tick del timer, flujo de metricas y estados de jobs. No reiniciar Server
   ni otros contenedores. Mantener imagen anterior y comandos de rollback
   preparados. No ejecutar una compra o envio de prueba en produccion.
6. Si falla el despliegue, detener el nuevo Worker y restaurar su imagen
   anterior **solo despues** de comprobar que no hay jobs `preparing`,
   `sending` o `acceptance_unknown` y que no quedan llamadas SES en vuelo. El Worker
   anterior reintentaria una lease `sending` vencida y puede duplicar correo.
   Si los hay, conservar el nuevo Worker detenido y reconciliar primero;
   no ejecutar `down` de la migracion con filas A3. Registrar el incidente.

El cierre A3 requiere CI verde, revision de ambos PR, comprobacion de alarma
y estados tras un despliegue autorizado, y conciliacion de todo job retenido.
Las dos copias no rastreables quedan archivadas sin reproceso. Hasta entonces
A3 permanece pendiente.
