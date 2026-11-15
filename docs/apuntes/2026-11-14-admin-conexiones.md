# GET /admin/conexiones (14-nov)

La pantalla de inicio del administrador decía que el WebSocket "aún no está implementado",
aunque ms13 ya atiende `/ws`. Faltaba el endpoint del contrato para que la administración vea
su estado.

- `GET /admin/conexiones`: `disponible` (falso sin db04), `sockets` y `usuarios` conectados
  (`Hub.Conectados`) y `dependencias`, el mismo reporte de `/salud` (db04, db05, inf02, JWKS).
- Autorización con las cabeceras de inf01: sin `X-Usuario-Id` 401; sin `ADMINISTRADOR` en
  `X-Usuario-Roles` 403. inf01 ya enruta `/api/admin/conexiones` a ms13.

Verificación: `make calidad` en `golang:1.25` (vet, staticcheck, golangci-lint sin hallazgos,
cobertura 91,9 %) y Postman con db04, db05 e inf02 en contenedores: 5 peticiones, 7 aserciones,
0 fallos (3 nuevas).
