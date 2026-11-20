# Contratos — ms13 Gateway tiempo real

> **Estado: borrador.** Solo se enuncian los endpoints, mensajes y eventos que debe tener el servicio. Los esquemas de los mensajes, los códigos de cierre y el versionado se definirán durante el desarrollo.

**Convenciones de rutas**

- `/ws` se expone a través de inf01 (Nginx) con upgrade a WebSocket; el JWT se valida al abrir la conexión.
- Las rutas `/admin/*` se exponen como `/api/<ruta>` y requieren rol administrador.

## Endpoints

| Tipo | Ruta | Acceso | Descripción |
|---|---|---|---|
| GET (upgrade) | `/ws` | JWT | Apertura de la conexión WebSocket. |
| GET | `/admin/conexiones` | JWT · administrador (inf01 pasa `X-Usuario-Id` y `X-Usuario-Roles`) | **Implementado (14-nov):** `{ disponible, sockets, usuarios, dependencias (mismo reporte de /salud), consultadoEn }`; 401 sin usuario, 403 si no es ADMINISTRADOR. |

## `/ws` (implementado el 8-nov)

**Handshake.** El navegador no puede mandar cabeceras en un WebSocket, y el token en `?token=` quedaría en los logs de inf01. Por eso viaja en el subprotocolo:

```js
new WebSocket('wss://accionesud.online/ws', ['acciones-ud', accessToken]);
```

ms13 elige `acciones-ud` y valida el token antes del upgrade, lo mismo que `GET /auth/verificar` de ms01:
- firma RS256 con el JWKS de ms01 (caché por `kid`, recarga ante uno desconocido a lo sumo cada 30 s);
- `iss`, `exp`, `sub` y `jti`;
- `jwt:deny:{jti}` y `sv` contra `jwt:deny:usuario:{sub}` en db05;
- cuenta no `INACTIVO`.

| Respuesta | Cuándo |
|---|---|
| 101 | Token válido. |
| 401 `sin_token` / `token_invalido` | Sin subprotocolos, token alterado, vencido o revocado. |
| 403 `cuenta_inactiva` | El usuario está INACTIVO. |
| 503 `no_disponible` | Falta db04, o db05 o el JWKS no responden. |

**Durante la conexión**
- Ping cada 30 s.
- Cuando vence el token, ms13 cierra con **4401** (`token vencido`). El frontend vuelve a abrir con el token renovado; de hecho reconecta en cada renovación.
- Cada `WS_REVISION_REVOCACION` (10 s por defecto) ms13 vuelve a revisar en db05 `jwt:deny:{jti}` y `sv`. Si el token se revocó (logout, cambio de roles o de estado) cierra con **4403** (`token revocado`). Si db05 no responde, el socket sigue abierto hasta que venza el token.
- Con `UsuarioEstadoCambiado` (ms01) ms13 cierra de inmediato los sockets de ese usuario con **4403** (`sesion revocada`), en la instancia que los tenga.
- Ante un 4403 el frontend renueva el token una vez: si ms01 se lo da (por ejemplo, la cuenta quedó `OPERACIONES_RESTRINGIDAS`), reconecta; si no, se queda desconectado.
- Si db04 no deja suscribir, cierra con 1013 (`try again later`).
- El cliente todavía no manda mensajes (`suscribir {ticker}` llegará con los ticks).

**Mensajes al cliente.** Lo que llega a `usuario.{id}` de db04 se reenvía tal cual, como texto JSON `{ "tipo", "datos" }`. ms13 se suscribe a ese canal solo mientras el usuario tenga sockets abiertos en la instancia.

| `tipo` | Publica en `usuario.{id}` | `datos` |
|---|---|---|
| `notificacion` | ms08, con cada aviso nuevo | El aviso tal como lo da `GET /notificaciones` de ms08: `id`, `codigo`, `titulo`, `texto`, `enlace`, `entregas`, `leida`, `creadaEn`. |
| `orden.estado` | ms13, con `OrdenEstadoCambiado` (ms04) | El evento tal como llegó: `eventId`, `tipo`, `ocurridoEn`, `ordenId`, `usuarioId`, `estadoAnterior`, `estadoNuevo`, `actor`, `actorId`, `motivo`. |
| `saldo` | ms13, con `SaldoActualizado` o `PortafolioActualizado` (ms06) | El evento tal como llegó; `datos.tipo` dice cuál es. `SaldoActualizado` trae `disponible`, `reservado`, `moneda`, `tipoMovimiento`, `monto` y `ordenId`; `PortafolioActualizado` trae `ticker`, `cantidad`, `costoPromedio`, `ordenId` y `pygRealizada` (contratos de ms06). |
| `alerta` | ms13, con `AlertaDisparada` (ms07) | El evento tal como llegó: `reglaId`, `usuarioId`, `ticker`, `direccion`, `umbral`, `precio`, `recurrente`. |
| `chat.mensaje` | ms12, con cada mensaje del chat del escenario 6 (18-nov) | El mensaje tal como lo da `GET /asesoria/chat` de ms12 (`id`, `autorId`, `autorRol`, `texto`, `creadoEn`, `leidoEn`) más `asociacionId`, `inversionistaId` y `comisionistaId`. Se publica al inversionista y al comisionista. |

`sesion.cerrar` es interno: ms13 lo publica en `usuario.{id}` con `UsuarioEstadoCambiado` y no se reenvía al navegador; la instancia que tiene los sockets los cierra con 4403.

**Consumidor de `ms13.eventos`** (vhost `/soporte`; inf05 crea la cola, sus enlaces y la DLQ):
- No tiene lógica de negocio: elige el `tipo` del mensaje y publica en `usuario.{usuarioId}`.
- Prefetch de 50 mensajes; confirma cada uno después de publicarlo en db04.
- Si db04 falla, reintenta 3 veces con espera creciente y luego manda el mensaje a `ms13.eventos.dlq`.
- Va directo a la DLQ, sin reintentos, lo que no es JSON y lo que no trae `tipo` o un `usuarioId` UUID válido.
- Si inf02 se cae, reconecta cada 5 s.

## Mensajes WebSocket (previstos)

| Dirección | Mensaje | Descripción |
|---|---|---|
| Cliente → servidor | `suscribir {ticker}` | Empieza a recibir los ticks de una acción. |
| Cliente → servidor | `desuscribir {ticker}` | Deja de recibirlos. |
| Servidor → cliente | `tick` | Precio en tiempo real de un ticker suscrito. |
| Servidor → cliente | `orden.estado` | Cambio de estado de una orden del usuario (implementado el 11-nov). |
| Servidor → cliente | `saldo` | Cambio de saldo o portafolio del usuario (implementado el 11-nov). |
| Servidor → cliente | `alerta` | Alerta de precio disparada (implementado el 11-nov). |
| Servidor → cliente | `chat.mensaje` | Mensaje nuevo del chat comisionista–inversionista (ms12, 18-nov). ms13 no cambia: reenvía lo que llega a `usuario.{id}`. |

## Canales Redis Pub/Sub (db04)

| Canal | Dirección | Uso |
|---|---|---|
| `ticks.{ticker}` | Suscribe (de ms03) | Precios en tiempo real. |
| `usuario.{id}` | Suscribe y publica (ms08, ms12 y el consumidor de eventos de ms13) | Entregar un mensaje `{ tipo, datos }` a los sockets del usuario: `notificacion` (ms08), `chat.mensaje` (ms12), `orden.estado`, `saldo` y `alerta`; `sesion.cerrar` cierra sus sockets. |

## Eventos consumidos (RabbitMQ, vhost `/soporte`)

| Evento | Publicador | Mensaje al cliente |
|---|---|---|
| `OrdenEstadoCambiado` | ms04 | `orden.estado` |
| `SaldoActualizado`, `PortafolioActualizado` | ms06 | `saldo` |
| `AlertaDisparada` | ms07 | `alerta` |
| `UsuarioEstadoCambiado` | ms01 | Cierra los sockets del usuario con 4403. ms01 ya invalidó sus access tokens; el frontend renueva y vuelve a conectar si la cuenta sigue habilitada. |

## Eventos publicados en RabbitMQ

Ninguno.
