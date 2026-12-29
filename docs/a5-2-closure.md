# A5.2 — Registro, roles y perfiles de compradores

Referencia de aceptación: `OSMI_A5_lista_maestra_reglas_y_pruebas.md`, sección A5.2. Esta etapa usa `wip/a5-2-registro-perfiles` y depende de los cinco candidatos A5.1 siguientes. Para revisar solo A5.2, compara cada rama con su SHA base.

**Resultado: 11 de 11 controles con evidencia local.** La auditoría de cuentas reales, la integración de las ramas y la verificación posterior a una liberación se mantienen pendientes de autorización.

| Repositorio | PR A5.1 | SHA base de A5.2 |
| --- | --- | --- |
| osmi-server | 15 | `232991ebd4bc0e999585bad8c5dbaa0403191084` |
| osmi-gateway | 5 | `aafd3c743fbb0220a27823f126d9e622adeb5b2e` |
| osmi-protobuf | 2 | `2350baff027dfaf5385a6d13c88ec7276e419c0e` |
| osmi-db | 4 | `d7a78b341016ff2dbb4d210c0256a42ba1a2ea8a` |
| osmi-front | 5 | `e75d9e4d1e49a7d2471a4064d1828ab14437c76f` |

## Controles originales

| Control | Evidencia local y estado |
| --- | --- |
| A5.2.01 | PASS local. El registro público ya encolaba la verificación y creaba el rol `customer`. Al solicitar staff o admin, la prueba de Server comprueba el rol, flags, identificación y firma del token, además del registro persistido. |
| A5.2.02 | PASS local. Se conservó la transacción de alta. Un conflicto de unicidad en el perfil revierte la creación del usuario y conserva el perfil preexistente. Dos confirmaciones simultáneas solo crean una cuenta. |
| A5.2.03 | PASS local. Edge verifica registro, sesión, estado vacío, revocación, reingreso y expiración con mensajes de interfaz. La integración confirma que revocar una sesión deja vigente otra. El login vuelve a registrar la actividad y usa un identificador distinto por sesión. |
| A5.2.04 | PASS local. Edge comprueba navegación por rol efectivo, incluidos staff, admin y retorno a comprador. El panel de organizador conserva sus comprobaciones propias y la regresión de revocación pasó. |
| A5.2.05 | PASS local. Server mantiene la autoridad sobre rol, cuenta activa y acceso al recurso. Gateway requiere autenticación antes de revocar una sesión y Server restringe la operación a la sesión presentada. Un usuario desactivado queda sin renovación. |
| A5.2.06 | PASS local. Migraciones 1→29 y 16→29 en PostgreSQL 18/PostGIS, con un perfil invitado anterior a la 17. El alta crea un perfil propio sin alterar el vínculo del invitado. La cuenta con correo coincidente no puede consultar el pedido del invitado sin su prueba privada. |
| A5.2.07 | PASS local. Alta e inicio de sesión con el mismo nombre y correo mantienen el perfil invitado separado. La confirmación solo autoriza por propietario persistido o por la prueba privada aplicable. Se comprobó que la consulta no modifica el pedido histórico. El teléfono no participa en la resolución de propiedad. |
| A5.2.08 | PASS local del informe y procedimiento. `osmi-db/scripts/a5_2_audit_accounts.sql` comprobado en base sintética antes y después de la migración 17. La inspección y cualquier reparación de cuentas reales se reservan para una operación productiva autorizada. |
| A5.2.09 | PASS local. El checkout resuelve la cuenta activa y el perfil en PostgreSQL, exige el correo propio y deja a los invitados sin vínculo. La integración rechazó el correo discordante y comprobó en PostgreSQL que el `customerId` provisto por el navegador no altera la propiedad de un pedido autenticado ni de uno invitado. |
| A5.2.10 | PASS local. El frontend completa checkout invitado mediante orden e intento de pago sin consultar el directorio de clientes. La integración hace checkout de invitado con un perfil histórico del mismo correo. |
| A5.2.11 | PASS local del alcance A5.2. La cuenta heredada con correo sin verificar conserva su checkout propio. El acceso a pedidos anteriores continúa restringido por propietario persistido o prueba privada, sin inferir propiedad a partir del correo. La recuperación general del invitado se conserva en A5.4. |

## Reproducción local

- Server: `go test ./internal/application/services ./internal/shared/security ./internal/application/handlers/grpc -run 'Test(JWTTokenTypes|RefreshToken|Logout|PublicCustomerRegistrationAndLoginIsolated)' -count=1 -v`. La prueba PostgreSQL exige `OSMI_A5_TEST_DATABASE_URL`, `osmidb_test`, host y puerto loopback, esquema 29 limpio y marcador `osmi-checkin-isolated-v1`.
- Gateway: `go test ./internal/server -run '^TestA5RegistrationAuthorizationLiveStackIntegration$' -count=1 -timeout 5m`. La regresión final pasó en 147,547 s. Usa el Server compilado con `-tags=a5_isolated_stripe`, el binario de pruebas de `cmd/email-worker`, Redis y PostgreSQL aislados. El fixture usa Stripe y correo simulados y retira sus filas puntuales. Los nombres de las variables y guardas están al inicio de la prueba.
- Front: `npm run test:auth`, `npx tsc --noEmit`, ESLint de los archivos modificados, `npm run build` y `node --test --test-concurrency=1 tests/customer-registration-browser.test.mjs tests/admin-role-gate.test.mjs tests/organizer-panel-browser.test.mjs`. Los navegadores emplean perfiles temporales y servicios loopback.
- DB: `python -B tests/verify_a5_migrations.py`. La prueba crea PostgreSQL/PostGIS descartable sin red, valida la auditoría antes y después de la migración 17, prueba instalación, actualización y restauración sintética y elimina el contenedor etiquetado.
- Protobuf, desde PowerShell: `$env:GOWORK='off'; go test ./...`. La compilación del contrato pasó. Se conserva el contrato fijado en A5.1. A5.2 no añade RPC ni migraciones.

## Auditoría de cuentas y liberación

1. Con autorización productiva, ejecutar `psql -X -qAt -f scripts/a5_2_audit_accounts.sql` contra el esquema objetivo mediante una conexión privada de solo lectura y los mecanismos de autenticación aprobados. El archivo devuelve un objeto de conteos en una instantánea de solo lectura. No copiar filas, correos ni identificadores al informe público.
2. Antes de migrar, detener la liberación si hay variantes de correo que impedirían crear los índices, roles de privilegio inesperados o perfiles sin resolver que afecten a una cuenta legítima. Los perfiles de invitado y de cuenta que comparten correo son un caso admitido y pueden representar titulares distintos. Un correo heredado sin verificar tampoco demuestra por sí solo una anomalía.
3. Revisar cada anomalía en un canal administrativo restringido. Verificar identidad y titularidad por un canal aprobado, documentar el motivo y el alcance del ajuste, verificar pago y referencias antes de cualquier cambio, y registrar operador, aprobación y comprobaciones anterior y posterior. Para una cuenta legítima sin perfil, crear un perfil propio después de verificarla. La coincidencia de correo, nombre o teléfono no autoriza alterar pedidos, perfiles de invitado ni boletos. Revisar privilegios heredados con el administrador responsable antes de corregirlos. Respaldar y verificar restauración antes de ejecutar cambios autorizados.
4. La liberación requiere integrar primero los candidatos A5.1 siguiendo `a5-1-release-gates.md`, revisar los alcances de los PR, coordinar Front, Gateway y Server y validar el recorrido de cuenta después del despliegue autorizado. Los cambios de sesión usan el contrato y el almacenamiento de revocación ya previstos en A5.1. La respuesta de renovación ahora informa la caducidad real del token emitido.

Los cambios se limitan al registro de compradores, su sesión y su propiedad. La solicitud pública de organizador requiere sus propias reglas y contrato. Sigue vigente la comprobación de verificación por correo de A5.1 con el Email Worker. El cliente actual conserva una cookie de sesión que usa JavaScript para llamar al Gateway, con `Secure` en HTTPS y `SameSite=Lax`. La migración a una sesión `HttpOnly` requeriría cambiar la arquitectura de acceso desde el navegador y se reserva para una revisión independiente.
