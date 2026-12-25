# A5.3 — «Mis boletos» y visualización privada del QR

La lista maestra `OSMI_A5_lista_maestra_reglas_y_pruebas.md` define el gate original: orden pagada → lista propia → apertura propia → QR correcto → lectura sin consumo, con pruebas negativas de propiedad.

**Resultado local. Los controles A5.3.01–A5.3.10 pasaron.** La integración HTTP → Gateway → mTLS → Server → PostgreSQL pasó en 145,571 segundos. Edge pasó en 53,596 segundos, incluidas dos aperturas y la decodificación del PNG. Las 22 regresiones del Front, ESLint, compilación y TypeScript pasaron. El esquema aislado quedó en 29 limpio, con cero usuarios, perfiles, órdenes, boletos y bloqueos sintéticos.

El primer ensayo de autoridad usaba un boleto sintético sin orden pagada. El fixture actualizado ejercita el límite financiero y la suite integrada comprueba por separado la exclusión de una orden pendiente. La primera prueba de Edge detectó dos lecturas por apertura en modo desarrollo. Se canceló el trabajo pendiente durante el desmontaje y la repetición confirmó una lectura por apertura.

## Base y revisión de cambios

La rama `wip/a5-3-mis-boletos` deriva de estos candidatos de A5.2:

| Repositorio | SHA base A5.2 |
| --- | --- |
| osmi-server | `71d9f9b49b66157e651a785fcad7ddbb2187cbf5` |
| osmi-gateway | `130bc1d2ef18f95a01f67572d1b3f75e305265f4` |
| osmi-protobuf | `2350baff027dfaf5385a6d13c88ec7276e419c0e` |
| osmi-db | `d23e7620b5331d77424ae088f8ddde6cb674050c` |
| osmi-front | `fdad033d22e40c27962cbb9be10c0cd05519d5f4` |

Para revisar únicamente esta etapa, comparar cada candidata contra su SHA base. Si se abre un PR antes de integrar A5.2, seleccionar `wip/a5-2-registro-perfiles` como base; si A5.2 ya se integró, confirmar primero que su contenido forme parte de la base elegida y volver a revisar las diferencias.

## Alcance original y comprobaciones

| Control | Criterio de la lista maestra | Evidencia de aceptación |
| --- | --- | --- |
| A5.3.01 | El panel lista solo boletos de órdenes pagadas pertenecientes al usuario validado, sin duplicar registros al recargar. | Historial de varios pedidos, otro comprador, exclusión de pedido pendiente, filtro, dos páginas y recarga sin duplicados. |
| A5.3.02 | Mostrar estado vacío correcto si no ha comprado; error recuperable y sesión expirada llevan a login sin perder datos. | Edge con cuenta nueva, desconexión, error de API, reintento, 401 y aviso en login. |
| A5.3.03 | Cada tarjeta debe permitir abrir el boleto propio; respuesta de detalle privada incluye QR real. | Apertura propia, PNG decodificable y denegación en Server y en la interfaz. |
| A5.3.04 | Detalle con evento, tipo, fecha, lugar, código, estado y QR correspondientes; identificar comprador/datos necesarios sin exponer otros clientes. | HTTP compara evento y tipo persistidos, fecha, lugar, QR y titular; la UI consume la forma JSON del Gateway. |
| A5.3.05 | No confundir fecha de creación/venta con fecha del evento. | Fecha del evento comparada con PostgreSQL, fecha de venta distinta y representación en el huso horario del evento. |
| A5.3.06 | El QR se obtiene solo desde endpoint autorizado; no se expone en listado público, caché compartida, logs, URL pública o respuestas a terceros. | Peticiones propias, ajenas, anónimas y de catálogo; prueba de caché y logs; el PNG se muestra dentro del documento. |
| A5.3.07 | Consultar o mostrar QR varias veces es estrictamente lectura: no cambia estado, check-in, contador, inventario ni historial de acceso. | Comparación de filas completas de boleto, pedido y tipo antes y después de dos lecturas. El registro de acceso de OSMI vive en los campos de check-in del boleto. |
| A5.3.08 | Mostrar correctamente vendido, utilizado, cancelado y reembolsado; no presentar QR anulados como válidos. | Estados persistidos y renderizados; QR suprimido para utilizado, cancelado, reembolsado y acceso en revisión. |
| A5.3.09 | Personal de acceso usa validación/check-in por evento en rutas separadas; el comprador solo lee. | Suite integrada de A5.1 reutilizada para permisos, evento equivocado y rotación tras transferencia. |
| A5.3.10 | Mantener prestaciones móviles y datos funcionales mínimos, conservando el rediseño profesional y promociones fuera de esta etapa. | Apertura y lectura en Edge, tanto escritorio como 390 px, sin desbordamiento horizontal. |

## Cambios y alcance de liberación

- Se reutilizan la identidad del Gateway sobre mTLS, la propiedad actual de cada boleto y la política de caché privada de A5.1. El historial aplica pago confirmado o historial de reembolso, y descarta reservas y órdenes pendientes. El registro del pago original no cambia de dueño al transferirse un boleto.
- El detalle propio devuelve datos del evento y el nombre del titular actual del boleto. El QR se genera a partir de la credencial vigente del boleto ya autorizado; se oculta si fue utilizado, cancelado, reembolsado o tiene un bloqueo de reembolso. Compras invitadas y sus pruebas de confirmación conservan el flujo existente.
- El contrato de Protobuf es aditivo, fijado por Server y Gateway a `v1.0.9-0.20261225061117-f6dae2e32fb3`. DB no requiere migración nueva. El historial de A5.3 depende del esquema, de las restricciones de propiedad y de los estados financieros ya incorporados en A5.1 y A5.2.
- Para una liberación autorizada, integrar primero las dependencias, verificar la revisión y el esquema aplicados, coordinar Server y Gateway con el contrato fijado, y después publicar el Front. Confirmar `Cache-Control: private, no-store` a través del dominio de API para lecturas propias y rechazadas y revisar el comportamiento de Cloudflare sin divulgar el cuerpo. Mantener los flags de transferencias y reembolsos con los valores previamente autorizados. El paso que levantará cada flag requiere validación y autorización separadas.
- La rama WIP del Front excluye los despliegues automáticos de Vercel. La consulta posterior al respaldo devolvió cero despliegues de esa rama. Quedan pendientes las verificaciones autorizadas de la liberación productiva.

## Reproducción local

- Protobuf: `./scripts/verify-generation.ps1` con versiones fijadas y `go test ./...` con `GOWORK=off`.
- Server: `go test ./internal/application/handlers/grpc ./internal/application/services ./internal/infrastructure/repositories/postgres -run 'Test(ListTickets|.*Ticket.*|.*CheckIn.*)' -count=1`.
- Gateway: `go test ./internal/middleware -run 'Test(PrivateNoStore|LogRoute|AccessLog)' -count=1` y `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1 -timeout 5m`. Recuperar las variables locales de la prueba según [A5.2](a5-2-closure.md). La prueba registra los actores sintéticos y verifica sobre PostgreSQL aislado los cambios exactos; Stripe y correo son simulados.
- Front: `node --test tests/customer-registration-browser.test.mjs`, `npm run test:auth`, ESLint de los archivos modificados y `npm run build`. El navegador usa una copia temporal del perfil, API simulada en loopback y un PNG de prueba decodificado con el mismo lector que usa el escáner del Front.
