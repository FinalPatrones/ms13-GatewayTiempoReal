# 2026-11-08 · Base de calidad y configuración de las conexiones

Rama `chore/ms13/calidad/base-configuracion`. Primer contacto con el repositorio (§9 de `repositorios/CLAUDE.md`).

## Qué se hizo

- **Calidad:** `Makefile` con `calidad` (build, vet, staticcheck, golangci-lint, pruebas con `-race` y cobertura ≥ 80 %), `integracion` y `local`; `.golangci.yml` con la misma base que ms03; `.github/workflows/calidad.yml` en `ubuntu-latest`.
- **Configuración** (`internal/app/config.go`): las URL de db04, db05 e inf02 se validan al arrancar sin mostrar la URL en el error (lleva la clave).
- **`/salud`** (`internal/salud`): PING a db04 y db05, conexión AMQP a `/soporte` y descarga del JWKS de ms01, en paralelo y con plazo. Siempre 200.

## Decisiones

1. **Sin carpeta en Infisical.** Todo lo que ms13 necesita llega en `ms13.datos.env` (rol `bases_datos` de inf05: `redis_cache_clientes` y `redis_state_clientes` ya incluían a ms13, y la cola `ms13.eventos` ya existía) o es público (JWKS). `ms13.env` solo trae `SECRET_APP`.
2. **`/salud` siempre 200.** El CD (`cd.yml`) hace `curl -f /salud`: si respondiera 503 con una base caída, un despliegue de ms13 fallaría por culpa de otra pieza. El estado real va en el cuerpo (`ok` o `degradado`).
3. **El JWT se valida en ms13 con el JWKS** (no con `auth_request` de inf01): el upgrade de `/ws` en inf01 no pasa por `/_auth/verificar`, y la ficha de ms13 pide validar el JWT en el handshake.

## Hallazgos

- **Redes:** el README decía que ms13 estaba en la red `edge`; el compose de inf04 lo pone en `backend` y `datos` (ancla `x-servicio`), así que alcanza ms01, inf02, db04 y db05.
- **inf05 no enlazaba `PortafolioActualizado` a `ms13.eventos`**, aunque los contratos de ms06 y ms13 lo listan. Corregido en `fix/inf05/bases-datos/ms13-portafolio-actualizado`.
- **`make integracion` con RabbitMQ:** un `docker exec rabbitmqctl` como root mientras el contenedor arranca crea `.erlang.cookie` con dueño root y RabbitMQ muere. La espera usa `docker exec -u rabbitmq … await_startup`.

## Verificación

- `make calidad` (golang:1.25): 0 hallazgos de golangci-lint y staticcheck; cobertura total 92,4 %.
- `make integracion` con Redis 7, RabbitMQ 4 y un JWKS de prueba: 2 peticiones, 4 aserciones, 0 fallos.
- Imagen Docker (el `Dockerfile` del CD) construida y `/salud` con 200 sin dependencias.
