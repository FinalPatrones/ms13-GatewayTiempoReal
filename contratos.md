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

## Mensajes WebSocket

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
| `usuario.{id}` | Publica y suscribe (entre instancias de ms13) | Entregar un evento a la instancia que tiene el socket del usuario. |

## Eventos consumidos (RabbitMQ, vhost `/soporte`)

| Evento | Publicador | Mensaje al cliente |
|---|---|---|
| `OrdenEstadoCambiado` | ms04 | `orden.estado` |
| `SaldoActualizado`, `PortafolioActualizado` | ms06 | `saldo` |
| `AlertaDisparada` | ms07 | `alerta` |
| `UsuarioEstadoCambiado` | ms01 | Cierra la conexión si el usuario queda restringido. |

## Eventos publicados en RabbitMQ

Ninguno.
