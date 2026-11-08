# Contratos — ms13 Gateway tiempo real

> **Estado: borrador.** Solo se enuncian los endpoints, mensajes y eventos que debe tener el servicio. Los esquemas de los mensajes, los códigos de cierre y el versionado se definirán durante el desarrollo.

**Convenciones de rutas**

- `/ws` se expone a través de inf01 (Nginx) con upgrade a WebSocket; el JWT se valida al abrir la conexión.
- Las rutas `/admin/*` se exponen como `/api/<ruta>` y requieren rol administrador.

## Endpoints

| Tipo | Ruta | Acceso | Descripción |
|---|---|---|---|
| GET (upgrade) | `/ws` | JWT | Apertura de la conexión WebSocket. |
| GET | `/admin/conexiones` | JWT · administrador | Métricas de conexiones activas. |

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
- Si db04 no deja suscribir, cierra con 1013 (`try again later`).
- El cliente todavía no manda mensajes (`suscribir {ticker}` llegará con los ticks).

**Mensajes al cliente.** Lo que llega a `usuario.{id}` de db04 se reenvía tal cual, como texto JSON `{ "tipo", "datos" }`. ms13 se suscribe a ese canal solo mientras el usuario tenga sockets abiertos en la instancia.

| `tipo` | Publica | `datos` |
|---|---|---|
| `notificacion` | ms08, con cada aviso nuevo | El aviso tal como lo da `GET /notificaciones` de ms08: `id`, `codigo`, `titulo`, `texto`, `enlace`, `entregas`, `leida`, `creadaEn`. |

## Mensajes WebSocket (previstos)

| Dirección | Mensaje | Descripción |
|---|---|---|
| Cliente → servidor | `suscribir {ticker}` | Empieza a recibir los ticks de una acción. |
| Cliente → servidor | `desuscribir {ticker}` | Deja de recibirlos. |
| Servidor → cliente | `tick` | Precio en tiempo real de un ticker suscrito. |
| Servidor → cliente | `orden.estado` | Cambio de estado de una orden del usuario. |
| Servidor → cliente | `saldo` | Cambio de saldo o portafolio del usuario. |
| Servidor → cliente | `alerta` | Alerta de precio disparada. |

## Canales Redis Pub/Sub (db04)

| Canal | Dirección | Uso |
|---|---|---|
| `ticks.{ticker}` | Suscribe (de ms03) | Precios en tiempo real. |
| `usuario.{id}` | Suscribe (de ms08; luego también de otras instancias de ms13) | Entregar un mensaje `{ tipo, datos }` a los sockets del usuario. Hoy: avisos de ms08 (`notificacion`). |

## Eventos consumidos (RabbitMQ, vhost `/soporte`)

| Evento | Publicador | Mensaje al cliente |
|---|---|---|
| `OrdenEstadoCambiado` | ms04 | `orden.estado` |
| `SaldoActualizado`, `PortafolioActualizado` | ms06 | `saldo` |
| `AlertaDisparada` | ms07 | `alerta` |
| `UsuarioEstadoCambiado` | ms01 | Cierra la conexión si el usuario queda restringido. |

## Eventos publicados en RabbitMQ

Ninguno.
