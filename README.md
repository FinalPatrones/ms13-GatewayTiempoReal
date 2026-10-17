# ms13 — Gateway tiempo real

Microservicio de **Acciones UD**, plataforma web de day trading del proyecto final de *Diseño Arquitectural de Software y Patrones* (Universidad Distrital).

| Campo | Valor |
|---|---|
| ID | ms13 |
| Dominio | Plataforma |
| Lenguaje / framework | Go · Gin |
| Almacenamiento | db04 redis-cache (Pub/Sub) · db05 redis-state (lectura de revocaciones) |
| Contratos | [contratos.md](contratos.md) (borrador) |
| Estado | Esqueleto del framework inicializado; sin lógica de negocio |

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
- `go-redis` para Pub/Sub y lectura de `jwt:deny:*`; `amqp091-go` para consumir de `/soporte`.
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

## Pendientes

- Redes de inf04: ms13 está en `edge` y necesita llegar a db05 (red `datos`) y a inf02 (red `backend`). Hay que confirmar a qué redes se conecta en el Compose.

## Ejecución local

Esqueleto con Gin v1.12.0 (Go 1.25). El punto de entrada es `cmd/servidor/main.go`, con un endpoint `GET /salud`.

```bash
go test ./...             # pruebas
go run ./cmd/servidor     # levanta el servicio en http://localhost:8080 (variable PUERTO)
curl localhost:8080/salud
```

Requiere Go 1.25 o superior.

## Referencias

- Catálogo de arquitectura, sección 6.1.
- [contratos.md](contratos.md)
