# OSMI Tickets — continuidad de A5.1

**Corte:** 9 de diciembre de 2026 (México). **Estado:** trabajo en progreso, sin despliegue de A5. **Leer primero** este documento y [`a5-checklist.md`](a5-checklist.md). La lista maestra original conserva las siete etapas y los identificadores A5.1.01–A5.1.25; este documento no cambia su numeración ni convierte resultados locales en productivos.

## Proyecto, etapas y reglas de continuidad

OSMI Tickets vende y entrega boletos con compra registrada o invitada. El recorrido incluye Front en Next.js, HTTP Gateway, gRPC Server, PostgreSQL/PostGIS, Stripe para pagos y un Email Worker separado. A1–A4 se cerraron antes de este trabajo. **A5 está en desarrollo** y mantiene este orden: A5.1 seguridad de datos y endpoints; A5.2 cuentas y permisos; A5.3 panel «Mis boletos» y QR; A5.4 recuperación de invitados; A5.5 correo incorrecto y reclamaciones; A5.6 pruebas integradas; A5.7 verificación productiva. No empezar A5.2 hasta cerrar A5.1 o documentar expresamente su bloqueo.

Las cinco copias de trabajo están en `C:\Users\RescateLocal\Downloads\OSMI-A5-Work\{osmi-server,osmi-gateway,osmi-protobuf,osmi-db,osmi-front}`. Bases locales antes de guardar continuidad: Server `fe4ee2d30c23`, Gateway `9066a8a35ebe`, Protobuf `b48b3f74f77d`, DB `58601f0c7ade`, Front `bb3083f03a07`. El Front estaba en `fix/a5-registration-errors`; las otras cuatro copias estaban en `main`. No inferir que producción cambió al guardar estas ramas.

### Corte Git de continuidad

Todos los repositorios quedaron en `wip/a5-1-continuidad-20261209`, con commit WIP y rama del mismo nombre subida a `origin`. El commit de Server recibió esta actualización documental posterior a la tabla: consultar `git rev-parse HEAD` para el SHA final.

| Repositorio | Commit WIP del primer corte | Estado |
| --- | --- | --- |
| osmi-protobuf | `3af3b04bf57dc33f0267e6a6429775ece1008187` | Push confirmado; solo `go.work` local sin seguimiento. |
| osmi-db | `214ee04dd613c1072670375ee5754268c14d4a8c` | Push confirmado; árbol limpio. |
| osmi-server | `871d00963275cae3088fd874e16c5e89d1ff30cd` | Push confirmado antes de esta actualización documental; verificar HEAD. |
| osmi-gateway | `49ba2fd115ad88c705c1d652aca1e4a93bcb95c5` | Push del primer corte confirmado; el test WIP/FAIL se corrigió en la unidad posterior. |
| osmi-front | `325524c41143fe751875ada958abc03675b1d76d` | Push confirmado; árbol limpio. |

Los workflows GitHub inspeccionados solo publican imágenes con `push` a `main` o `workflow_dispatch`; los despliegues productivos requieren disparo manual. Front no tiene workflow GitHub local; Vercel creó automáticamente una **vista previa** desde la rama WIP. Una consulta posterior a Vercel confirmó que los despliegues marcados `production` siguen asociados a `main`, incluido `bb3083f` como el más reciente. No se abrió PR ni se ejecutó CI de los commits finales, merge, release o despliegue productivo.

## 25 controles A5.1 (copia fiel del estado anterior)

**Interpretación:** `PASS local` solo cubre la prueba citada en `a5-checklist.md`, no el gate completo ni producción. La primera prueba de stack real quedó en **FAIL por limpieza de fixture**; el 10 de diciembre se corrigió y su repetición acotada terminó **PASS**, sin elevar los 25 controles completos a PASS.

| Control | Estado | Evidencia o bloqueo principal |
| --- | --- | --- |
| A5.1.01 | Parcial | Inventario y anónimo; 26 GET privados, 23 escrituras rechazadas y descubrimiento por rol pasaron en stack aislado. Faltan escrituras permitidas/pagos y matriz completa. |
| A5.1.02 | PASS local | Allowlist exacta por método/ruta y negativos Gateway; falta verificación productiva. |
| A5.1.03 | Parcial | JWT, revocación, cabeceras y mTLS unitarios; comprador A/B, staff A, organizador A, admin, claims falsos e inactivo pasan en lectura integrada. Falta matriz completa. |
| A5.1.04 | Parcial | Dueño ve QR en stack; B, staff y organizador reciben 404; admin ve metadatos sin QR. Falta mutación/transferencia integrada. |
| A5.1.05 | Parcial | Lista propia integrada y alias heredados 501 pasan; faltan filtros, paginación y dueño transferido. |
| A5.1.06 | Parcial | Perfil usuario/cliente y lista de clientes por comprador, staff, organizador y admin pasan; faltan mutaciones y minimización exhaustiva. |
| A5.1.07 | Parcial | PATCH ticket rechazó comprador/staff/organizador y estado financiero incluso para admin; ticket/stock intacto. Faltan mutaciones permitidas. |
| A5.1.08 | Parcial | Ruta HTTP de expiración devuelve 501 a usuarios autenticados y 401 a invitado; el guard admin del servicio no es accesible allí. Exigirlo si se implementa. Faltan rutas de pago/estado. |
| A5.1.09 | PASS local | Remitente derivado de actor, receptor validado; transferencia pública cerrada. |
| A5.1.10 | PASS local | Dos transferencias concurrentes en PostgreSQL, una ganadora. |
| A5.1.11 | PASS local | QR anterior inválido, QR nuevo válido, boleto ajeno intacto en prueba aislada. |
| A5.1.12 | Parcial | Validación de solo lectura y check-in atómico por evento probados; descubrimiento HTTP de evento A/B por rol pasa. Falta flujo HTTP de validar/consumir QR. |
| A5.1.13 | Parcial | Staff/organizador solo ven A, admin A/B; PATCH de B rechazado para comprador/staff A/organizador A y evento intacto. Falta escritura positiva y revocación integrada. |
| A5.1.14 | Implementado | Front consulta rol actual en backend; falta navegador y sesión manipulada. |
| A5.1.15 | Parcial | Visibilidad pública aislada; tipo activo de evento visible pero sin venta abierta aún requiere decisión y prueba. |
| A5.1.16 | PASS local | Venta dentro de lock; precio editado concurrentemente y límite por tipo repetido probados. |
| A5.1.17 | PASS local | Reserva independiente 501 para comprador/admin, 401 invitado; inventario intacto. CreateOrder conserva reserva atómica. |
| A5.1.18 | Parcial | Prueba privada de orden/intent/confirmación; falta integración y corte de pedidos pendientes antiguos. |
| A5.1.19 | PASS local | Prueba aleatoria de 256 bits, hash persistido; IDs solos no prueban posesión. |
| A5.1.20 | Parcial | Secreto en POST/sessionStorage y caducidad de 24 h; faltan dos pestañas, logs y recuperación A5.4. |
| A5.1.21 | Parcial | Carreras Stripe/expiry y reuso aislados; falta navegador con retorno, recarga y doble clic. |
| A5.1.22 | Parcial | Webhook firmado e idempotencia aislada; límite 4 MiB probado; falta matriz integrada completa. |
| A5.1.23 | Parcial | No-store y varios errores/logs corregidos; registro aún enumera correo existente. |
| A5.1.24 | Parcial | Alias de boletos y reserva aislada 501; transferencia apagada 503 en stack local. Faltan equivalentes de escritura/pago. |
| A5.1.25 | Parcial | Parche temprano planteado, sin PR, CI de commits finales, digests ni preflight productivo. |

No hay PASS global de A5.1. Las mejoras adicionales se registran como subítems, sin renumerar: A5.1.16.a precio bajo lock, .16.b límite con tipo repetido, .22.a tamaño de webhook, .23.a caché privada, .04.a QR solo al dueño y .23.b redacción de errores/logs. La existencia de cuenta revelada por registro es A5.1.23.c y sigue abierta.

## Cambios guardados en las copias y dependencias

- **Protobuf:** contrato local añade `checkout_proof`, cambia confirmación a POST y expone `qr_credential` solo en respuesta privada de detalle; los tres archivos Go generados cambian junto a `proto/osmi.proto`. `go.work` es una herramienta local que referencia las tres copias Go y **no debe publicarse**.
- **Server:** autorización ligada a usuario activo y enlaces persistidos, lectura QR del dueño, transferencia condicional con rotación QR, reserva directa deshabilitada, visibilidad y vendibilidad de catálogo, precio/currency/tax bajo bloqueo, prueba de confirmación hasheada en metadatos existentes, límites de webhook y redacción parcial. Contiene además fundación de registro A5.2 mezclada en la copia: debe separarse o justificar dependencia antes de un parche mínimo.
- **Gateway:** allowlist exacta, identidad/mTLS, respuestas privadas sin caché, transferencia cerrada por defecto, webhook acotado; `internal/server/a5_live_stack_integration_test.go` tiene PASS de un subconjunto integrado tras reparar el teardown, ver abajo.
- **DB:** migración 17 nueva para unicidad de correo de cuentas y perfiles invitados/registrados separados; **no aplicada a producción**. No modificar migraciones ya productivas ni ejecutar 17 sin auditoría/backup/autorización.
- **Front:** registro/login de comprador, checkout invitado sin lectura global de clientes, prueba de confirmación en almacenamiento de pestaña, retorno Stripe, pantalla de éxito ligada a pago/fulfillment y control admin consultado al Server. Cambios visuales de Hero/Footer/dashboard comparten la copia y deben separarse del parche urgente.

El contrato local aún no tiene versión publicada para que Server y Gateway de CI compilen juntos sin `go.work`. Orden de integración pendiente: Protobuf → Server/Gateway/Front revisados; migración 17 solo si el alcance aprobado requiere la fundación de registro. La prueba de confirmación A5.1 usa metadatos de orden existentes, por lo que la autorización de compra no necesita migración nueva por sí misma.

## Evidencia local ya obtenida (no repetir sin cambio técnico)

- Gateway: tabla de los 43 métodos/rutas declarados contra frontera anónima, JWT alterado/revocado, cabeceras de identidad, mTLS, transferencia cerrada, no-store y webhook >4 MiB: PASS en las pruebas aisladas indicadas por `a5-checklist.md`.
- Server: negativos de dueño A/B, usuario inactivo, rol comprador/organizador, Stripe/proof y check-in por evento; PostgreSQL aislado con carrera de transferencias, QR antiguo, inventario, webhook duplicado, idempotencia y edición concurrente real de precio: PASS según pruebas anteriores registradas en `a5-checklist.md`. La edición concurrente de precio bloqueó checkout hasta el commit y usó el precio nuevo en orden, boleto y línea.
- Front: TypeScript y tests de autenticación, checkout, errores y persistencia de referencia de compra terminada en la misma pestaña: PASS según la ejecución previa. La compilación y pruebas de la fundación de registro/invitado se documentan en `a5-customer-and-guest-foundation.md`.
- La ejecución del 9 de diciembre con Server binario + Gateway real + PostgreSQL aislado acertó sus aserciones de registro A/B, ticket/QR, perfiles, claims y usuario inactivo, pero el comando **terminó FAIL** por teardown: buscó el ticket por código, dejó la fila y falló al borrar su tipo. El intento previo había fallado por salida `INSERT 0 1` de psql; se corrigió con `-q`.
- El 10 de diciembre se corrigió el teardown para seleccionar el ticket por el tipo sintético y borrar todo en una transacción. Se compiló un binario nuevo que enlaza gRPC y salud solo a `127.0.0.1`, con entorno mínimo sintético sin heredar credenciales del usuario. El mismo test integrado terminó **PASS**, incluido teardown. Cubrió el subconjunto mencionado; faltan staff entre eventos, organizador, admin, todas las rutas equivalentes y navegador/Stripe simulado. No hubo Stripe, SES ni datos productivos.
- Base aislada: `OSMI_TEST_DATABASE_URL=postgres://osmi@127.0.0.1:55440/osmidb_test?sslmode=disable`, migración 17 y guardia `osmi-checkin-isolated-v1`. El binario nuevo es `C:\Users\RescateLocal\Downloads\OSMI-A5-Work\a5-server-loopback-test.exe`. Los binarios y la base son locales, fuera de Git. Un recuento antes y después de la repetición quedó igual: 1 ticket, 1 tipo, 1 evento, 1 organizador y 4 usuarios/perfiles sintéticos de pruebas anteriores. Esos residuos **no fueron borrados**; no tocan producción.
- En la revisión anterior, Windows registró el 9 de diciembre a las 20:02 una regla añadida y luego modificada para `a5-server-test.exe`; las dos reglas inbound Allow del perfil Público, TCP/UDP, estaban entonces habilitadas con Any. El binario no estaba ejecutándose y el binario nuevo de loopback no tenía una regla nueva. El propietario autorizó posteriormente deshabilitar solo las dos reglas; resultado actualizado en «Próximas tareas exactas». Los registros locales no vinculan causalmente esos eventos al aviso «This content can't be shown».

Para reproducir **solo si hay un cambio técnico**: establecer `GOWORK` al `go.work` local en `osmi-protobuf`, compilar `osmi-server/cmd` con `GOPROXY=off` al binario nuevo de loopback, definir `OSMI_A5_SERVER_BINARY` y el `OSMI_TEST_DATABASE_URL` de arriba, y ejecutar `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1 -v` en Gateway. La prueba incluye guardia de base, certificados/credenciales sintéticos y no llama a Stripe/SES. **No reutilizar el binario anterior con regla de entrada pública.**

## Producción, datos históricos y límites reales

Últimas revisiones productivas informadas por el propietario (7 de diciembre): Gateway `d7ec28312061476a1ea9e006a67184d9d6fcd7bd`, Server `0daa297005f508b9c5d99bb3c9bba524b6744143`; Front reportado `bb3083f`. Esas revisiones conservan exposiciones críticas previas en rutas de clientes/boletos/reserva y en prueba insuficiente de confirmación. **No se ha hecho preflight productivo actual ni desplegado A5**. El Email Worker A3, SES API, Stripe, inventario, compras y servicios productivos no se tocaron en este trabajo.

La prueba privada de checkout de invitado dura 24 horas; no es recuperación duradera. Su expiración no elimina pago, orden ni boleto. Un comprador activo enlazado en DB puede consultar su orden histórica propia aunque no tenga prueba nueva; un invitado sin prueba no obtiene datos solo con pedido, email o ID Stripe. La recuperación de ese invitado corresponde a A5.4. El registro público todavía diferencia un correo existente (`AlreadyExists`): riesgo de enumeración abierto; no afirmar que un cambio de texto resuelve el canal. Transferencias deben permanecer apagadas hasta que A5.3 muestre al receptor el QR vigente. Consultar QR no debe consumirlo. Aun con pruebas locales, las carreras y el corte de Stripe requieren prueba de compatibilidad de los commits finales.

Clasificación de datos: (1) fixtures del PostgreSQL local son sintéticos, recreables y pueden limpiarse **solo en el entorno guardado** al retomar; (2) cuentas/pedidos/boletos antiguos de demostración en producción podrían archivarse después de auditoría de dependencias y aprobación, sin adjudicación automática por email; (3) pagos Stripe reales, registros financieros, compradores legítimos, credenciales vigentes y trazabilidad se conservan. No borrar ni migrar la base productiva para acomodar datos ficticios. La depuración de demostración se planifica por separado.

## Parche anticipado: propuesta pendiente, no liberación

Es razonable priorizar un parche porque las revisiones productivas reportadas contienen autorización insuficiente. Alcance mínimo por revisar: Protobuf del proof/confirmación/QR, Server de autorización y ventas seguras, Gateway de rutas exactas/no-store/transferencia cerrada, y Front de checkout/retorno/admin seguro. Separar mejoras visuales y, si técnicamente posible, la migración 17 de registro. **No hay PR aprobado, CI de commits finales, digest inmutable ni respaldo/preflight actual**. La reversión a imágenes vulnerables no es segura: mantener checkout en mantenimiento y corregir hacia delante con imágenes revisadas o mitigación de acceso hasta verificar un reemplazo. Nunca usar el workflow Compose general para esta corrección. El plan detallado está en `a5-checklist.md`.

## Próximas tareas exactas

1. El propietario autorizó deshabilitar solamente las dos reglas de entrada para el ejecutable temporal antiguo `a5-server-test.exe`. TCP `23F879C3-3DD8-4B12-9A9A-85CE30824D83` y UDP `DAA3829E-B7A3-42B5-B927-3F4C6E1E682E` se verificaron `Enabled=False`; ninguna otra regla ni Defender Firewall cambió. No atribuir a esto los avisos de interrupción de Codex: no hay prueba causal. No volver a ejecutar el binario antiguo.
2. El test local `TestA5RegistrationAuthorizationLiveStackIntegration` pasó el 10 de diciembre con 26 casos privados de método GET/ruta/rol, descubrimiento de eventos para comprador, staff A, organizador A y admin, QR solo del propietario, alias heredados cerrados, claims falsos e inactivo. Corre en 127.0.0.1 con mTLS y PostgreSQL 18/PostGIS guardado, sin Stripe/SES. Sus filas nuevas se limpiaron; el recuento posterior siguió en 4 usuarios A5, 1 evento A5 y 0 asignaciones staff antiguas. El primer intento ampliado falló por supuestos del test sobre un evento sintético previo y un campo QR vacío; el segundo encontró HTTP 429 del limitador real; la versión final respeta 10/s y pasó sin desactivar el control. Los residuos **anteriores** permanecen en la base aislada.
3. La segunda unidad integrada del 10 de diciembre añadió 23 escrituras rechazadas por método/ruta/rol: PATCH boleto/cliente/evento, reserva independiente, transferencia apagada y expiración. `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1` terminó PASS y confirmó boleto, evento e inventario intactos. El primer intento de esta unidad fue FAIL por esperar 403 en expiración: el handler activo devuelve 501 a todos los autenticados; se corrigió la expectativa y se documentó el límite, sin habilitar la ruta. Completar ahora escrituras permitidas con estado antes/después, pagos, check-in/validación de QR por HTTP y rutas equivalentes. El limitador usa `X-Forwarded-For` sin verificar un proxy confiable: A5.1.23.d sigue pendiente de revisión/corrección local. No elevar ningún control parcial a PASS global.
4. Probar Front/Stripe simulado: retorno, recarga, dos pestañas, doble clic, pago pendiente/histórico sin prueba, confidencialidad y compatibilidad; auditar endpoints equivalentes y logs. Resolver catálogo de evento visible con venta cerrada y la enumeración de correos con decisión de alcance A5.1/A5.2.
5. Revisar diff completo, separar parche temprano mínimo y fundación A5.2, revisar compatibilidad de contratos/CI, preparar PR/digests/backup/reversión y pedir autorización independiente **antes** de cualquier cambio productivo.

**Reserva para la rama visual:** no editar simultáneamente `src/app/checkout/page.tsx`, `src/app/success/page.tsx`, `src/lib/checkout-flow.ts`, `src/lib/purchase-confirmation.ts`, `src/lib/api.ts`, `src/proxy.ts`, `src/app/(auth)/login/page.tsx`, `src/app/(auth)/register/page.tsx`, `src/app/(dashboard)/dashboard/page.tsx`, `src/app/(dashboard)/dashboard/scanner/page.tsx` ni `next.config.ts` sin coordinar merge. Hero/Footer contienen cambios secundarios en esta rama; revisarlos al integrar el diseño.

**Restricciones:** no AWS, EC2, Cloudflare, Stripe, PostgreSQL productivo, despliegues, migraciones productivas, pagos, envíos SES, recepciones DLQ ni consumo de QR real sin autorización. Conservar las dos copias privadas históricas de DLQ sin subirlas a Git. No declarar A5.1 PASS, no iniciar A5.2 y no repetir pruebas ya aprobadas sin una razón técnica.
