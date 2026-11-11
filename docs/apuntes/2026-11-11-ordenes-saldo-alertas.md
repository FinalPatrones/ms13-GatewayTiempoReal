# Órdenes, saldo y alertas en tiempo real (S5-12)

11-nov-2026 · rama sugerida `feat/ms13/tiempo-real/ordenes-saldo-alertas`

## Qué se hizo

- **`internal/eventos`**: consumidor de `ms13.eventos` (`/soporte`).
  - Traduce cada evento a `{ tipo, datos }` y lo publica en `usuario.{usuarioId}` de db04:
    - `OrdenEstadoCambiado` → `orden.estado`
    - `SaldoActualizado` y `PortafolioActualizado` → `saldo`
    - `AlertaDisparada` → `alerta`
    - `UsuarioEstadoCambiado` → `sesion.cerrar`
  - `datos` es el evento tal como llegó.
  - Prefetch de 50 y confirmación manual.
  - Si db04 falla, 3 intentos con espera creciente y después a la DLQ. Lo inválido va directo a la DLQ.
  - Si inf02 se cae, reconecta cada 5 s.
- **Hub**: `sesion.cerrar` no se reenvía al navegador. Cierra los sockets del usuario con **4403** en la instancia que los tenga.
- **Revocación durante la conexión**: cada `WS_REVISION_REVOCACION` (10 s) se revisa en db05 `jwt:deny:{jti}` y `sv` contra `jwt:deny:usuario:{sub}`; si se revocó, cierre 4403. `Validador.Vigente` es la misma revisión del handshake.
- **Frontend** (`FrontEnd`):
  - `TiempoReal.de(tipo)` y `TiempoReal.cambios(...)`. `cambios` agrupa en 200 ms los mensajes seguidos de una liquidación.
  - Con 4403 el frontend pide un token nuevo una sola vez en lugar de reintentar con el revocado.
  - Pantallas que se actualizan solas: detalle de la orden (deja de consultar cada 3 s si el socket está conectado), historial de órdenes, fondos, portafolio, ticket de Operar y alertas.

## Decisiones

1. **Pasar el evento tal cual.** ms13 no tiene lógica de negocio: no recorta ni renombra campos. Así un campo nuevo de ms04 o ms06 llega sin tocar ms13.
2. **`sesion.cerrar` viaja por el mismo `usuario.{id}`.** La instancia que consume el evento no es necesariamente la que tiene el socket. El canal del usuario ya resuelve ese reparto.
3. **4403 en vez de 4401.**
   - Con 4401 (token vencido) el frontend reconecta solo.
   - Con 4403 reconectar con el mismo token sería un bucle de 401. Por eso renueva una vez: si la cuenta quedó restringida, ms01 da otro token y vuelve; si está inactiva o hizo logout, se queda desconectado.
4. **Revisión periódica en lugar de un evento de logout.** ms01 no publica el logout. Revisar db05 cada 10 s por socket es una lectura barata (`EXISTS` y `GET`). Si db05 no responde, el socket sigue abierto hasta que venza el token, a lo sumo 15 min.
5. **Las pantallas recargan desde la API** en lugar de armar los valores con el evento. La valorización del portafolio y la cantidad ejecutada vienen de ms06 y ms04. El estado de la orden sí se cambia al instante con el evento.

## Cómo se verificó

- `go vet`.
- `go test` con 90,3 % de cobertura:
  - Traducción de cada evento.
  - Reintentos y DLQ.
  - Entregas AMQP con un acknowledger falso.
  - De punta a punta con miniredis y **dos usuarios conectados**: cada uno recibe solo lo suyo en menos de 1 s.
  - `UsuarioEstadoCambiado` cierra solo los sockets del usuario.
  - Token revocado durante la conexión: cierre 4403.
  - db05 caído no cierra el socket.
- `TestConRabbitMQReal` corre contra un RabbitMQ real con `RABBITMQ_URL_PRUEBA`.
- `TestEjecutarPuertoOcupado` se cuelga en Windows desde antes, porque Windows deja abrir `:puerto` con `127.0.0.1:puerto` ocupado. En Linux (CI) pasa.
- Frontend: `ng test` (340 pruebas), `tsc`, ESLint y Prettier en los archivos tocados.
