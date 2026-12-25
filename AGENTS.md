# Política de acceso y trabajo para OSMI Tickets

Estas instrucciones aplican a los repositorios y tareas de OSMI Tickets. Mantienen la numeración y los criterios originales de sus prioridades.

## Cuentas privadas y servicios sensibles

El propietario opera personalmente las sesiones y cuentas de AWS, Stripe, Vercel, Cloudflare, Cloudinary, correo y cualquier otro servicio que contenga información personal, financiera o sensible. Codex no controla, navega, consulta ni explora directamente esas sesiones o cuentas, tampoco por conectores o CLI. Usa únicamente la evidencia sanitizada que el propietario comparta. No solicites, busques, copies, leas, imprimas ni divulgues credenciales, claves privadas, tokens, valores sensibles, información personal de compradores o datos financieros individuales.

## Repositorios y pruebas de desarrollo

Codex puede trabajar en los repositorios autorizados de OSMI, consultar GitHub, editar código dentro del alcance aprobado, ejecutar pruebas locales aisladas, crear ramas, hacer commits y respaldar avances en las ramas WIP autorizadas. Antes de un push, verifica que no provoque publicación, despliegue ni otros efectos no autorizados. Conserva localmente el trabajo si el efecto del push no puede verificarse. Las operaciones habituales de desarrollo no requieren una nueva autorización por cada paso.

## Consultas operadas por el propietario

- Indica la plataforma, consola o terminal exacta, el comando completo y comprobable y su propósito.
- Explica qué datos consulta, qué modificaciones produce si las hay, si hay costos o riesgos y cómo proceder si falla.
- Solicita solo la salida necesaria. Identifica qué omitir y evita comandos que puedan imprimir credenciales, información personal, cuerpos de mensajes o datos financieros individuales.
- Trabaja en secuencia. Espera el resultado antes de dar un paso que dependa de él. Agrupa únicamente consultas independientes y seguras, con su alcance y tratamiento de fallos.
- Para PostgreSQL productivo, usa transacciones de solo lectura y metadatos o conteos agregados. Para colas, usa propiedades y métricas. Evita recibir, borrar, modificar, reenviar o reprocesar mensajes.

## Límites y evidencia

Una autorización de lectura permite preparar instrucciones para que las ejecute el propietario. Las modificaciones de producción o infraestructura, fusiones, respaldos y snapshots, despliegues, migraciones, pagos, devoluciones y envíos reales conservan sus autorizaciones independientes. Documenta qué se verificó, dónde y con cuál evidencia, y deja abiertos los controles que carezcan de evidencia.
