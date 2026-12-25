# A5.6 — Pruebas integrales de seguridad y reglas de negocio

Esta matriz conserva los quince controles de la lista maestra. El punto de partida es `wip/a5-5-atencion-compradores` en los cinco repositorios. Los candidatos de validación están en `wip/a5-6-integracion-seguridad`. La migración 32 es aditiva y depende de las tablas de la migración 31. Las migraciones anteriores siguen intactas.

**Resultado A5.6. 15/15 PASS local.** La integración final en esquema 32 duró 226,75 segundos. Se verificaron en el mismo stack las compras, los reembolsos, las transferencias HTTP, el QR y check-in, el registro y los dos recorridos de recuperación. En Edge, el QR excepcional se leyó del PNG real. Cerrar la vista retiró la consulta, y revocar la reclamación rechazó una copia ya mostrada. Los dos formatos de un boleto concurrentes registraron un solo acceso.

## Corrección encontrada durante la integración

A5.5 revocaba la sesión de visualización, pero el QR que había mostrado era el QR original. Una copia que ya se hubiera obtenido podía permanecer válida. A5.6 emite un QR independiente para el caso excepcional. El lector autorizado comprueba el alias, que el caso siga vigente, el alcance por boleto y la huella del QR original. La misma fila de boleto y la misma transacción controlan el acceso con el QR original y el de soporte. Una transferencia, invalidación o cambio de la credencial original deja fuera de alcance al alias anterior. Se mantiene la autorización por evento.

Cerrar la vista o vencer la sesión de 30 minutos limita la consulta. La revocación administrativa del caso invalida también una copia del QR de soporte. El QR original conserva su ciclo de vida y los accesos ya asentados conservan la auditoría. La función queda subordinada a la puerta de A5.5. Un binario anterior no admite el nuevo alias. La migración no rellena la huella de casos anteriores ni reinterpreta una copia del QR original emitida por un binario anterior. A5.5 quedó sin liberar. Si apareciera evidencia de un caso excepcional previo, se revisará individualmente antes de activar el flujo. La reversión de la migración 32 elimina los alias y conserva pedidos, pagos, propiedad y QR originales. Un retroceso debe apagar la recuperación excepcional antes de volver a un binario sin esta separación y contemplar las credenciales emitidas y los eventos en curso.

## Matriz original

| Control | Criterio conservado | Evidencia de cierre |
| --- | --- | --- |
| A5.6.01 | Suite de Server, Gateway, Front y Protobuf sobre PostgreSQL compatible, incluidas migración 17 y filas previas. | **PASS local.** El recorrido A5.1–A5.5 comparte PostgreSQL 32, Gateway, mTLS, Server y procesos de Worker con transporte simulado. Los contratos se verificaron en el módulo independiente. |
| A5.6.02 | Actores invitados, clientes A/B, staff de dos eventos, organizadores con distintos estados y administrador, con lecturas y escrituras. | **PASS local.** Matriz HTTP por rol y recurso, con rutas equivalentes, permisos efectivos, revocaciones y cambio de estado del organizador. |
| A5.6.03 | Alta atómica de cuenta y perfil, fallo de perfil, correo histórico, sesión y login. | **PASS local.** `TestPublicCustomerRegistrationAndLoginIsolated` y `TestCustomerRegistrationAtomicAndGuestHistoryIsSeparate` incluyen rollback de perfil, caducidad, concurrencia y separación de invitado. |
| A5.6.04 | Propiedad correcta en compra con cuenta e invitada, correo distinto, cliente ajeno y duplicados. | **PASS local.** `TestOrderCustomerOwnershipIntegration` y el recorrido conjunto compararon la relación de pedido y boletos con el comprador efectivo. |
| A5.6.05 | Catálogo publicado, oculto y en borrador, tipo no comprable y stock sin reserva lateral. | **PASS local.** Lecturas y denegaciones HTTP, submatriz de catálogo y comparación de existencias y órdenes. |
| A5.6.06 | Retorno y reanudación de Stripe, prueba privada, pestañas, reintentos, callbacks y un solo efecto financiero. | **PASS local.** Stripe simulado, confirmación histórica y privada, callbacks y fulfillment en el recorrido común. `TestProcessPaidOrderConcurrentIsIdempotent` conservó un boleto, una venta y cero reservas residuales para su orden. |
| A5.6.07 | QR privado y de solo lectura, con datos del evento y sin alterar el boleto. | **PASS local.** Vista propia, ajena y anónima, comprobaciones PostgreSQL antes y después y lectura del PNG privado en Edge. |
| A5.6.08 | Transferencia autorizada y atómica, nuevo propietario y QR vigente, revocación del previo y alcance por evento. | **PASS local.** Ensayo PostgreSQL con dos destinatarios, validación por evento y vista del propietario actual. La matriz conjunta también ejecuta el endpoint de transferencia con su puerta activada solo en un Gateway local. |
| A5.6.09 | Validate y Check-in separados, permiso de evento, consumo único y compatibilidad con credenciales anteriores. | **PASS local.** Validación de solo lectura, personal ajeno denegado y carrera de QR original y excepcional con un solo acceso registrado. |
| A5.6.10 | Recuperación por correo con OTP y privacidad, límites, caducidad, uso único, concurrencia y navegador. | **PASS local.** A5.4 en Edge sobre esquema 32, OTP legítimo y casos negativos, aislamiento por pedido y fin de sesión. |
| A5.6.11 | Atención por correo erróneo o inaccesible, cotejo, impostor, folio opcional, datos mínimos y ausencia de otro cobro. | **PASS local.** A5.5 en Edge y PostgreSQL 32, citas y revisores sintéticos, Stripe/SES simulados y revocación administrativa del QR de soporte. La comparación de PostgreSQL anterior al check-in explícito conservó pedido, pago, boleto e inventario. |
| A5.6.12 | Worker, SES, outbox A3, supresiones y alarmas A2 con estados inciertos. | **PASS local.** `TestA56OutboxUncertaintyAndFeedbackOnAccumulatedSchema`, Worker real con transporte simulado y seis pruebas de monitores. Se retuvo el intento incierto sin reintento y los eventos tardíos preservaron la supresión. |
| A5.6.13 | Privacidad transversal, rutas, caché, CORS, redirección, registros, errores y cabeceras. | **PASS local.** Matriz de Gateway, límites y origen del relay, caché privada, URLs y errores sanitizados. El QR excepcional se decodificó localmente para la prueba sin imprimir su contenido. |
| A5.6.14 | Datos históricos preservados, QR originales, roles, migración, restauración y reversión aislada. | **PASS local.** Migración nueva hasta 32, actualización desde 16, comparación de esquemas, restauración y retroceso y reaplicación de 32 sin cambiar las filas históricas de compra, QR y roles. |
| A5.6.15 | Discriminación entre E2E, verificaciones locales, CI remoto y pruebas reservadas para otra etapa o para liberación. | **PASS local.** Límites productivos y operativos descritos abajo. La compilación y CI son complementarios a la evidencia de navegador, PostgreSQL y transporte simulado. |

## Reproducción

- PostgreSQL 18/PostGIS. Ejecutar `python -B tests/verify_a5_migrations.py` desde DB. El script crea un contenedor etiquetado sin red, aplica toda la secuencia, restaura una copia sintética y revierte y reaplica la migración 32 sobre la copia. La fila histórica conserva el QR original y los roles.
- El recorrido conjunto exige `osmidb_a56` en el clúster sintético `127.0.0.1:55440`, usuario aislado `osmi`, migración 32 limpia y marcador único `osmi-a56-isolated-v1`. Redis de pruebas usa `127.0.0.1:56379`.
- Desde Server, construir `go build -tags a5_isolated_stripe -o <binario> ./cmd` y `go test -c -o <worker> ./cmd/email-worker`. Usar esos artefactos solo en el ensayo. Para la versión ordinaria, omitir el tag y compilar Server y Worker por sus entradas normales.
- Desde Gateway, ejecutar `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1 -v -timeout 12m`. La variable `OSMI_A56_TEST=1` activa los casos de recuperación general, soporte excepcional y la matriz de compra/roles/reembolso/check-in dentro del mismo Server, Gateway, Worker de prueba y esquema. Configurar `OSMI_A5_SERVER_BINARY`, `OSMI_A5_WORKER_TEST_BINARY`, `OSMI_A5_FAKE_STRIPE_BINARY=1`, `OSMI_TEST_DATABASE_URL` para la base aislada y `OSMI_A5_REDIS_URL` para Redis local. `OSMI_A54_FRONT_ROOT` y `OSMI_A55_FRONT_ROOT` apuntan al Front local para que los dos recorridos en Edge sean obligatorios.
- Para las regresiones de Server sobre ese mismo esquema, usar la conexión aislada en `OSMI_TEST_DATABASE_URL`, `OSMI_A5_TEST_DATABASE_URL` y `OSMI_A56_DATABASE_URL`. Ejecutar las pruebas focalizadas de registro y perfil, concurrencia de pagos, propietario, QR, conciliación y `TestA56OutboxUncertaintyAndFeedbackOnAccumulatedSchema`. Ejecutar además `python -B -m unittest discover -s deploy/tests` para los monitores sin AWS.
- Protobuf mantiene el contrato `v1.0.9-0.20261225080014-225ddad2b186` que Server y Gateway referencian de forma independiente. El cambio en su rama A5.6 habilita CI y conserva los archivos de generación, el contrato y el módulo.
- Front completó 22 pruebas de autenticación y compra, 12 de transporte y estado del Scanner, y seis regresiones de navegador con datos simulados. La prueba de reembolsos falló inicialmente porque su servidor sintético esperaba la ruta antigua sin paginación. Se ajustó al contrato del dashboard y pasó por separado. La prueba de transferencia de PostgreSQL dejó un cliente sintético al conservar una referencia al propietario anterior en la limpieza. Se identificó y retiró exclusivamente ese fixture, se corrigió la limpieza y pasó la repetición con los conteos de usuarios, clientes, órdenes, pagos, boletos, trabajos de correo, casos, sesiones y supresiones en cero. Las dos regresiones que inicialmente rechazaron el esquema nuevo pasaron después de añadir el marcador estricto de A5.6 al fixture.

## Revisiones verificables

| Repositorio | Commit verificado de código o pruebas |
| --- | --- |
| Server | `e697cc735ce71c3f84bb79a2b8a7c7a7bd031c70` contiene el runtime usado en el recorrido. El cierre añade la limpieza comprobada y esta documentación. |
| Gateway | `3b121a37fcf315c3eab968f25380d9cc47e08f02` |
| DB | `29f81a3655928a685841acd5cbe46716fb763989` |
| Protobuf | `e25fd9953cfc5128ced4ebc8583224492a0333d3` |
| Front | `9120056192e8f43b23915beba5623c61de1cce3b` |

El informe del cierre comprueba la conclusión de CI para la referencia exacta de cada rama, incluido el commit que incorpora esta matriz. La generación reproducible y las pruebas de contrato se ejecutan en Protobuf. DB ejecuta la suite de migraciones. Los trabajos de Server y Gateway hacen pruebas, verifican módulos y construyen imágenes de CI sin publicarlas. Server ejecuta también el escenario aislado de A3. Front comprueba TypeScript, lint, funcionalidad y compilación. El recorrido conjunto de navegador sigue siendo evidencia local.

## Pruebas reservadas y requisitos de liberación

La simulación se limita a procesos de loopback, identidades de prueba y bases descartables. La operación real de Stripe, SES, SQS/DLQ, IAM, alarmas, EC2, Vercel productivo, pagos y envíos sigue fuera de A5.6. Las alarmas se comprueban con configuración y monitores de prueba, sin provocar fallas en producción. En A5.5 quedan pendientes el proveedor institucional de videollamada, su privacidad real, personal autorizado, turnos, responsables, retención autorizada y capacidad de atención durante eventos. Se conserva A5-RF como requisito antes del primer cobro real. A5.7 requiere autorización independiente.

El push a la rama WIP habilita únicamente flujos de verificación. El SHA remoto y las conclusiones de GitHub Actions deben comprobarse por separado para cada repositorio. Los disparadores de publicación y despliegue siguen fuera de esta rama y Vercel tiene su despliegue deshabilitado por configuración.
