# ms13 — Gateway tiempo real

Microservicio de **Acciones UD**, plataforma web de day trading del proyecto final de *Diseño Arquitectural de Software y Patrones* (Universidad Distrital).

| Campo | Valor |
|---|---|
| ID | ms13 |
| Dominio | Plataforma |
| Lenguaje / framework | Go · Gin |
| Almacenamiento | db04 redis-cache (Pub/Sub) · db05 redis-state (lectura de revocaciones) |
| Contratos | [contratos.md](contratos.md) (borrador) |
| Estado | Base de calidad (`Makefile`, linters, CI) y configuración de sus conexiones; `/salud` muestra el estado de db04, db05, inf02 y el JWKS de ms01. El WebSocket `/ws` (JWT en el handshake, cierre por revocación) entrega avisos de ms08 y, desde `ms13.eventos`, el estado de órdenes, el saldo y las alertas. Faltan los ticks ([backlog](docs/backlog.md)). |

## Qué hace

Mantiene las **conexiones WebSocket** del navegador y envía en tiempo real los precios y los cambios que le interesan a cada usuario.

- Conexiones WebSocket autenticadas con el JWT al momento de abrirlas.
- Suscripción del cliente a los tickers que está visualizando.
- Reenvío de ticks desde `ticks.{ticker}` (db04).
- Reenvío de eventos por usuario: estado de orden, saldo y alertas disparadas.
- Reparto entre instancias mediante el canal `usuario.{id}`: la instancia que tiene el socket entrega el mensaje.
- Cierre de conexiones cuando el token se revoca o el usuario queda restringido.
- Latidos (heartbeats) y límites por conexión.

## Para qué lo hace

El dashboard de un day trader no puede depender de refrescar la página: los precios y el estado de sus órdenes deben llegar solos. Mantener miles de conexiones persistentes es un problema distinto al de atender peticiones REST, así que se separa en un servicio propio: una tormenta de conexiones no afecta a la API ni a los servicios de negocio. ms13 **no tiene lógica de negocio**: solo autentica, enruta y entrega.

## Cómo lo hace

**Stack previsto**

- Go con **Gin** para el endpoint `/ws` (upgrade) y las métricas de administración.
- Librería WebSocket madura para Go (por ejemplo `gorilla/websocket` o `coder/websocket`).
- `go-redis` para Pub/Sub y lectura de `jwt:deny:*`; `amqp091-go` para consumir de `/soporte` (ambas ya están en `go.mod`).
- Una goroutine por conexión: pocos KB cada una, miles de sockets por instancia.

**Flujo**

1. El navegador abre `wss://.../ws` a través de inf01 con su JWT. ms13 valida firma, expiración y que el `jti` no esté en `jwt:deny:{jti}` (db05).
2. El cliente envía `suscribir {ticker}`; ms13 se suscribe a `ticks.{ticker}` en db04 y reenvía cada tick.
3. Los eventos por usuario (`OrdenEstadoCambiado`, `SaldoActualizado`, `AlertaDisparada`) llegan por RabbitMQ (`/soporte`) a cualquier instancia; esta los publica en `usuario.{id}` (db04) y la instancia que tiene el socket los entrega.
4. Ante `UsuarioEstadoCambiado` (restringido) o un token revocado, se cierra el socket.

**Datos**

| Almacén | Contenido |
|---|---|
| db04 | suscripción a `ticks.*` y `usuario.{id}`; publicación en `usuario.{id}` |
| db05 | lectura de `jwt:deny:{jti}` |

**Eventos**

- Consume: `ticks.{ticker}` (Redis); `OrdenEstadoCambiado`, `SaldoActualizado`, `PortafolioActualizado`, `AlertaDisparada`, `UsuarioEstadoCambiado` (RabbitMQ, `/soporte`).
- Publica: `usuario.{id}` (Redis, reparto interno).

**Principios de diseño**

| Principio | Qué facilita |
|---|---|
| Sin lógica de negocio (pass-through) | No duplica reglas de otros servicios. |
| Sin estado compartido | El reparto vive en Redis; se agregan instancias sin coordinarlas. |
| Aislamiento | Las conexiones no afectan a la API REST ni a los servicios. |
| Seguridad en el handshake | Solo un usuario autenticado recibe sus datos; un token revocado cierra el socket. |

## Configuración

ms13 **no tiene secretos propios ni carpeta en Infisical**: las URL de sus bases (con sus claves) llegan en `/srv/acciones-ud/config/ms13.datos.env`, que escribe el rol `bases_datos` de inf05, y el JWKS de ms01 es público. `ms13.env` (rol `secretos_servicios`) solo trae `SECRET_APP`, que hoy no usa.

| Variable | Por defecto | Origen en la VPS | Uso |
|---|---|---|---|
| `PUERTO` | `8080` | — | Puerto HTTP (8113 en el host). |
| `REDIS_CACHE_URL` | vacío | `ms13.datos.env` | db04: `SUBSCRIBE ticks.{ticker}` (de ms03) y `usuario.{id}`. |
| `REDIS_STATE_URL` | vacío | `ms13.datos.env` | db05: lectura de `jwt:deny:{jti}` y `jwt:deny:usuario:{sub}`. |
| `RABBITMQ_URL_SOPORTE` | vacío | `ms13.datos.env` | inf02, vhost `/soporte`, cola `ms13.eventos`. |
| `MS01_JWKS_URL` | `http://ms01:8080/.well-known/jwks.json` | — | Llaves públicas para validar el JWT en el handshake. |
| `MS01_JWT_EMISOR` | `acciones-ud-ms01` | — | `iss` esperado (el mismo `MS01_JWT_EMISOR` de ms01). |
| `WS_ORIGENES` | vacío | Orígenes permitidos en `/ws` además del mismo host (p. ej. `localhost:4200` en desarrollo). |
| `WS_REVISION_REVOCACION` | `10s` | — | Cada cuánto se revisa en db05 si el token de un socket abierto se revocó. |
| `SALUD_TIEMPO_CHEQUEO` | `2s` | — | Plazo de cada chequeo de `/salud`. |

En el compose de inf04, ms13 está en las redes `backend` (ms01, inf02) y `datos` (db04, db05), así que alcanza todo por nombre.

### `/salud`

Siempre responde 200 (el CD y el monitoreo lo usan como prueba de vida) y detalla cada dependencia. Nunca muestra URL ni claves.

```json
{"servicio":"ms13","estado":"ok","dependencias":{
  "db04":{"estado":"ok"},"db05":{"estado":"ok"},"inf02":{"estado":"ok"},"ms01-jwks":{"estado":"ok"}}}
```

`estado` es `degradado` si alguna dependencia está en `error` (con un `detalle` corto) o `sin_configurar` (falta su variable).

## Ejecución local

Requiere Go 1.25 o superior. El punto de entrada es `cmd/servidor/main.go`; atiende SIGTERM y apaga en orden.

```bash
make local          # ms13 en http://localhost:8113 sin dependencias (/salud las muestra sin configurar)
make calidad        # go build, go vet, staticcheck, golangci-lint, pruebas con -race y cobertura >= 80 %
make integracion    # db04, db05 e inf02 en contenedores temporales + JWKS de prueba + colección Postman
```

Sin Go instalado: `docker run --rm -v "$PWD":/src -w /src golang:1.25 make calidad`.

## Referencias

- Catálogo de arquitectura, sección 6.1.
- [contratos.md](contratos.md)

## Licencia

Software propietario. © 2026 Daniel Mateo Ballesteros Molina, Carlos Alberto Barriga Gamez, Laura Culma y Alejandro Nuñez. Todos los derechos reservados.

No se permite usar, copiar, modificar, distribuir ni desplegar este código sin autorización escrita de los titulares. El docente y los evaluadores de la Universidad Distrital pueden consultarlo y ejecutarlo para revisarlo y calificarlo. Las dependencias de terceros conservan sus propias licencias. Las condiciones completas están en [`LICENSE`](LICENSE).
