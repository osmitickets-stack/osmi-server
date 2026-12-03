# Criterios de aceptación del correo transaccional

Estado: las pruebas de producción requieren autorización independiente. No repetir pagos para compensar fallas de correo.

| Capa | Prueba verificable | Criterio |
|---|---|---|
| IAM/IMDS | Desde Server, Gateway y Worker de reservas intentar abrir TCP/80 de IMDS sin leer metadatos; desde Email Worker probar obtención de credenciales sin imprimirlas | Solo Email Worker accede. El bloqueo persiste después de reinicio y recreación. La simulación IAM permite `ses:SendEmail` y `ses:SendRawEmail` solo del remitente aprobado y `sqs:ReceiveMessage`/`sqs:DeleteMessage` solo de la cola aprobada. |
| Compra y Outbox | Una compra controlada con cuenta registrada y buzón externo | Pago completado, un boleto, un job por orden, intento con `ses_message_id` persistido al aceptar SES API, sin otro cobro. |
| Entrega | Consultar el estado agregado del job y el buzón propio | Evento `Send` seguido de `Delivery`; job `delivered`, correo visible con QR renderizado, SPF/DKIM/DMARC PASS y boleto accesible en «Mis boletos». El QR nunca se imprime en logs; el scanner queda fuera de esta prioridad. |
| Reintento A3 | En base aislada, simular rechazo explicito, timeout despues de aceptacion y caida del Worker | Rechazo seguro pasa a `retrying` con limite; timeout o lease `sending` vencida pasa a `acceptance_unknown` sin reenvio automatico. El estado se reconcilia con evidencia SES rastreable. La entrega exactamente una vez no esta garantizada. |
| Concurrencia | En base aislada, dos despachadores y eventos duplicados/desordenados | Un claim activo por job; una entrega repetida no duplica estado ni supresión. `MessageId` de un intento no cambia. |
| Rebote y queja | Simulador SES a una dirección controlada, sin boleto ni datos comerciales; evento SNS→SQS | Evento llega una vez o más y se procesa idempotentemente. Rebote permanente/queja de un intento rastreado suprime solo el hash del destinatario; métricas, edad de cola, DLQ y alarmas quedan observables. Las pruebas del simulador sin etiqueta no alteran jobs comerciales. |
| Recuperación A3 | Detener/reanudar Worker en entorno aislado con job pendiente | Lease `preparing` vencida se reintenta con limite; lease `sending` vencida se retiene. Una DLQ mixta permite aplicar solo un evento validado y auditado sin tocar los demas. No se pierde la orden ni se crea otro boleto. |
| Privacidad | Inspeccionar nombres de variables del Worker y logs de prueba | Sin claves AWS/SMTP permanentes, correo completo, QR, MIME o respuesta cruda de SES en logs. |

La recepción en Principal no es garantía universal de entregabilidad. Para compras invitadas, el correo es el canal de entrega; «Mis boletos» pertenece a cuentas registradas antes de comprar.
