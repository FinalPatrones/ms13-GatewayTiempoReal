# Backlog — ms13 Gateway tiempo real

Tareas propias de este repositorio. Las globales y de interoperabilidad están en `ProyectoFinal/backlog.md`.

Estados: `[ ]` pendiente · `[~]` en curso · `[x]` hecho (con fecha).

## Hecho

- [x] 08-nov · Primer contacto (§9 de `repositorios/CLAUDE.md`): `Makefile` (`calidad`, `integracion`, `local`), staticcheck + golangci-lint (`.golangci.yml`), `.github/workflows/calidad.yml`, `docs/` (backlog, apuntes, `pr/` ignorada) y colección Postman. Rama `chore/ms13/calidad/base-configuracion`.
- [x] 08-nov · Configuración de las conexiones: `REDIS_CACHE_URL` (db04), `REDIS_STATE_URL` (db05) y `RABBITMQ_URL_SOPORTE` (inf02) desde `ms13.datos.env`; `MS01_JWKS_URL` y `MS01_JWT_EMISOR` con valores por defecto de la red backend. ms13 no necesita carpeta en Infisical.
- [x] 08-nov · `/salud` con el estado de db04, db05, inf02 y el JWKS de ms01 (siempre 200; sin URL ni claves en la respuesta).
- [x] 08-nov · Apagado ordenado con SIGTERM.
- [x] 08-nov · Redes: en el compose de inf04 ms13 está en `backend` y `datos` (el pendiente de la red `edge` del README quedó resuelto).
- [x] 08-nov · **`/ws`** (rama `feat/ms13/tiempo-real/ws-notificaciones`): handshake con el token en el subprotocolo `acciones-ud`, validado con el JWKS de ms01 y la revocación de db05; registro de sockets por usuario con `SUBSCRIBE usuario.{id}` en db04 mientras haya sockets; ping cada 30 s y cierre 4401 al vencer el token. Entrega los avisos de ms08 (`notificacion`) para el toast del frontend. Apunte `2026-11-08-ws-avisos.md`.

- [x] 11-nov · **S5-12 · Tiempo real de órdenes, saldo y alertas**:
  - Consumidor de `ms13.eventos` (`/soporte`): `OrdenEstadoCambiado` → `orden.estado`, `SaldoActualizado`/`PortafolioActualizado` → `saldo`, `AlertaDisparada` → `alerta`, publicados en `usuario.{id}`.
  - `UsuarioEstadoCambiado` → `sesion.cerrar`, que cierra los sockets del usuario con 4403.
  - Revisión periódica de la revocación del token (`WS_REVISION_REVOCACION`), que también cierra con 4403.
  - En el frontend, las pantallas de órdenes, saldo, portafolio y alertas se actualizan solas.
  - Apunte `2026-11-11-ordenes-saldo-alertas.md`.

## Pendiente (en orden)

- [ ] Verificar en la VPS, tras el merge, que `/salud/ms13` muestra las cuatro dependencias en `ok` (confirma que `ms13.datos.env` llegó).
- [x] 08-nov · ~~Handshake de `/ws`~~ (HU-23 CA2): validar el JWT RS256 con el JWKS de ms01 (caché por `kid`, recarga ante `kid` desconocido), `iss`, `exp`, `jwt:deny:{jti}` y `sv` contra `jwt:deny:usuario:{sub}` en db05, y `estado`. Decidir con el frontend cómo llega el token (cookie, subprotocolo `Sec-WebSocket-Protocol` o primer mensaje); evitar `?token=` porque queda en los logs de inf01.
- [ ] Registro de conexiones (usuario → sockets, ticker → sockets) con latidos ping/pong, límite de mensajes, tamaño y buffer de salida que descarta ticks viejos.
- [ ] Mensajes `suscribir` / `desuscribir {ticker}` y reenvío de `ticks.{ticker}` (db04) con **`SUBSCRIBE` por canal**: ms03 decide qué pedirle a Alpaca según los canales con suscriptores (`PUBSUB CHANNELS`); un `PSUBSCRIBE ticks.*` no cuenta (contrato en `ms03-DatosMercado/contratos.md`). Depende de ms03 `feat/ms03/streaming/ticks-redis`.
- [x] 11-nov · ~~Consumidor de `ms13.eventos` (`/soporte`)~~: `OrdenEstadoCambiado` → `orden.estado`, `SaldoActualizado`/`PortafolioActualizado` → `saldo`, `AlertaDisparada` → `alerta`, publicando en `usuario.{id}` para que la instancia con el socket lo entregue; `UsuarioEstadoCambiado` (INACTIVO u OPERACIONES_RESTRINGIDAS) cierra los sockets del usuario. Payloads en los `contratos.md` de ms04 y ms06. `PortafolioActualizado` necesita inf05 `fix/inf05/bases-datos/ms13-portafolio-actualizado`.
- [x] 11-nov · ~~Cierre por revocación durante la conexión~~ (logout o cambio de `sv`): revisar `jwt:deny` periódicamente o cerrar al llegar a `exp`.
- [ ] Contrato definitivo en `contratos.md`: esquema JSON de cada mensaje, códigos de cierre (4401 sin autenticación, 4403 restringido…) y versión.
- [x] 14-nov · `GET /admin/conexiones` (rol administrador, vía `/api/admin/conexiones` de inf01): sockets, usuarios y dependencias. Rama `feat/ms13/administracion/conexiones`. Apunte `2026-11-14-admin-conexiones.md`.
- [ ] OpenAPI en `/docs/openapi.json` (§10, `huma` o `swaggo`), con su `location ^~ /ms13/docs/` en inf04.
- [ ] Prueba de integración del WebSocket (en Go, Newman no lo cubre bien) y las peticiones HTTP en Postman.
- [x] 11-nov · ~~Cerrar el socket si el usuario queda restringido o hace logout~~ (4403: al instante con `UsuarioEstadoCambiado`, a lo sumo en 10 s con el logout).
- [ ] Verificar en la VPS que el Shovel `/critico` → `/soporte` (AUD-199) entrega `OrdenEstadoCambiado` y `SaldoActualizado` a `ms13.eventos`.
