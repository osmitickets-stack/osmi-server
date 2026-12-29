# A5.4 — Recuperación de compras de invitados

La sección A5.4 de `OSMI_A5_lista_maestra_reglas_y_pruebas.md` exige que un invitado recupere sus boletos sin cuenta ni folio, con verificación del correo original, alcance mínimo y respuestas neutrales antes de acreditar acceso.

**Resultado local. A5.4.01–A5.4.10 PASS.** Edge inició la solicitud desde un perfil vacío y obtuvo el código a través del Worker con SES simulado. La prueba integrada HTTP → Gateway → mTLS → Server → PostgreSQL → Worker → navegador pasó en 54,29 s. Pasaron el rechazo con el flag apagado, la regresión de A5.1–A5.3 en el esquema 29, el presupuesto de Gateway, la generación de Protobuf, la restauración sintética y los paquetes de Server y Worker. Las dos bases locales quedaron limpias tras las pruebas.

## Contrato de la unidad

El navegador usa `/recuperar-boletos` y su ruta privada de mismo origen `/api/guest-recovery/{acción}`. Esa ruta se comunica con Gateway, que entrega las llamadas al Server por mTLS. El Worker es el único proceso que emite correo.

| Acción | Entrada y resultado |
| --- | --- |
| `start` | Acepta el correo y devuelve la misma respuesta sin datos de compra. La solicitud queda en PostgreSQL. La elegibilidad y las supresiones se resuelven de forma asíncrona. |
| `verify` | Toma correo y código. Una verificación correcta consume el código y crea una sesión de 30 minutos, con las órdenes invitadas elegibles al solicitarlo. La ruta web retiene la credencial en una cookie HttpOnly, SameSite Strict y Secure en HTTPS. |
| `tickets` | Lista solo los boletos de las órdenes concedidas que siguen siendo recuperables. Usa cursor y páginas de 20. La respuesta incluye el tiempo restante de la sesión. |
| `ticket` | Entrega el detalle y el PNG del boleto autorizado si el boleto sigue apto para mostrar QR. Revalida el estado financiero y de propiedad en una instantánea de solo lectura. |
| `end` | Revoca la sesión y sus concesiones. El navegador descarta la cookie y retira los datos privados de la vista. |

El código es aleatorio, de un solo uso y válido 15 minutos desde la solicitud. El límite por buzón es de tres solicitudes por hora, con un código vigente a la vez y bloqueo tras cinco intentos erróneos. Gateway aplica un presupuesto adicional para emisión/verificación por origen de red y limita el cuerpo. La verificación de un código incorrecto usa la misma ruta de escritura para buzones válidos, aunque no tengan compras, y un mínimo de 80 ms antes de responder. Este mínimo reduce diferencias atribuibles al manejo de filas, sin atribuir a la red un tiempo de respuesta exacto.

La búsqueda conserva la escritura de la parte local del correo y normaliza el dominio. La cola guarda una huella del buzón y del código; el Worker obtiene el destinatario de la compra. Los pedidos antiguos ligados a un perfil invitado pueden recuperarse cuando ese perfil sigue sin cuenta y coincide con el buzón de compra. El alcance excluye reservas pendientes, boletos transferidos y compras ligadas a cuentas. La recuperación mantiene intactas la asociación de cada orden, sus pagos y sus boletos.

El Worker reutiliza SES API, el generador de códigos, las etiquetas de intento y las supresiones de correo de OSMI. Una respuesta incierta conserva el intento sin reenvío automático. El feedback repetido conserva el estado más avanzado y el feedback de queja o rebote permanente actualiza la supresión. El heartbeat de este ciclo entra en la comprobación de salud del Worker al activar A5.4. Los casos de correo mal escrito o buzón inaccesible continúan en A5.5.

La prueba de integración corrigió dos discrepancias de contrato. PostgreSQL usa `bounced` y `complained`, igual que el clasificador SES existente. El relay compara `Origin` con el host HTTP recibido porque Next.js normaliza la URL interna de loopback. La prueba comprobó el rechazo de otro origen y de cuerpos que superan 4 KiB, así como el cierre del acceso al volver a la pestaña anterior. La cookie queda limitada a las operaciones de recuperación.

## Controles originales

| Control | Evidencia requerida en esta unidad |
| --- | --- |
| A5.4.01 | Browser limpio, sin cuenta ni folio. El correo de la solicitud del navegador cruza Gateway, Server, PostgreSQL y Worker simulado. |
| A5.4.02 | Código entregado al buzón original. El titular ve las compras pagadas que quedaron dentro del alcance, incluidas las anteriores elegibles. |
| A5.4.03 | Solicitudes repetidas, presupuesto agotado, cinco intentos erróneos, caducidad, consumo único y consumo simultáneo. |
| A5.4.04 | Respuestas de solicitud para buzones con compra, sin compra y suprimidos. Verificación inválida con forma y mínimo de respuesta equivalentes. |
| A5.4.05 | Código del otro buzón, identificador de boleto ajeno y boleto de una compra posterior a la solicitud. |
| A5.4.06 | Listado tras verificar; detalle PNG por boleto concedido; rechazo sin sesión y de boletos fuera de alcance. |
| A5.4.07 | Snapshot de órdenes, pagos, boletos, acceso e inventario antes y después. Reinicio con aceptación incierta y feedback repetido sin duplicación. |
| A5.4.08 | Registro verificado posterior con el mismo correo, conservando el perfil invitado y las compras históricas sin vínculo nuevo. |
| A5.4.09 | Intento de envío duradero, dos Workers sin duplicados, queja y supresión, respuesta incierta y enlace a Ayuda para invitados sin acceso. |
| A5.4.10 | Cookie HttpOnly, recarga, segunda pestaña, cierre, expiración, caché privada y ausencia de credenciales en URL o almacenamiento web. |

## Ramas y liberación

La rama es `wip/a5-4-recuperacion-invitados`. Las comparaciones y eventuales PR apilados usan `wip/a5-3-mis-boletos` como base mientras A5.3 siga pendiente de integración.

| Repositorio | SHA base A5.3 |
| --- | --- |
| osmi-server | `2bfb4356a7cdeb3d5f6e7a055eacef878ba52429` |
| osmi-gateway | `968d6505477ad4c0ec4481103b1fd2804e6d51cb` |
| osmi-protobuf | `f6dae2e32fb34976d8e0064ca9f2049c46f933a6` |
| osmi-db | `d23e7620b5331d77424ae088f8ddde6cb674050c` |
| osmi-front | `9580dfc641b35ff2925fb647859324e2ae26e452` |

La migración 30 agrega las tablas de recuperación y el índice de búsqueda. Server y Gateway fijan Protobuf `v1.0.9-0.20261225064351-144a3019769c`. La instalación requiere aprobación independiente e integración de A5.1 a A5.3. Con respaldo y restauración comprobados, aplicar la migración antes de actualizar los consumidores. Revisar HTTPS y el origen de la ruta web, el presupuesto de Gateway desde el relay web, la salud del Worker y la política privada de caché. Tras autorización, habilitar `OSMI_GUEST_PURCHASE_RECOVERY_ENABLED` en Server y Worker y `NEXT_PUBLIC_OSMI_GUEST_PURCHASE_RECOVERY_ENABLED` en el Front. Transferencias y reembolsos conservan sus puertas independientes.

Para suspender el acceso, apagar el flag en los tres componentes. Los datos financieros y boletos permanecen en sus tablas originales. Durante una reversión o una reactivación, conservar los intentos para conciliación y revisar las solicitudes aún vigentes; no reactivar un intento con aceptación incierta. La migración inversa elimina concesiones y auditoría nuevas: su ejecución necesita autorización y respaldo, y no es el primer paso de reversión.

## Reproducción aislada

- Protobuf. Ejecutar `./scripts/verify-generation.ps1` con las versiones fijadas del compilador y de los generadores. Comprobar el módulo con `GOWORK=off`.
- DB. Ejecutar `python -B tests/verify_a5_migrations.py`. Crea PostgreSQL 18/PostGIS descartable y sin red, compara esquemas nuevos y actualizados y verifica la restauración de filas sintéticas.
- Server. El ensayo `TestGuestPurchaseFeedbackAndExpiredLeaseIsolated` pide `OSMI_A54_DATABASE_URL` con el destino exacto `osmidb_a54` en loopback y el marcador `osmi-a54-isolated-v1`. Verifica lease vencido, redelivery, feedback fuera de orden y supresión.
- Gateway y Front. Compilar Server con el tag de prueba `a5_isolated_stripe` y el binario de pruebas de `cmd/email-worker`. Ejecutar `TestA5RegistrationAuthorizationLiveStackIntegration` con el modo `OSMI_A54_TEST=1`, las rutas a ambos binarios, la base marcada anterior, Redis loopback y `OSMI_A54_FRONT_ROOT`. Gateway inicia Edge con un perfil nuevo y recoge la entrega del simulador SES local. Con `OSMI_A54_SERVER_DISABLED=1` verifica el rechazo del endpoint cuando el flag está apagado. Sin modo A5.4, la regresión anterior conserva el destino `osmidb_test` en esquema 29.
