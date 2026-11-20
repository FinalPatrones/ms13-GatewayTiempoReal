# `chat.mensaje` por `/ws` (escenario 6)

19-nov-2026 · rama `docs/ms13/tiempo-real/chat-mensaje`

ms12 publica cada mensaje del chat comisionista–inversionista en `usuario.{id}` de db04 (inversionista y comisionista) como `{ tipo: "chat.mensaje", datos }` (ms12 `feat/ms12/asesoria/chat-tiempo-real`, inf05 `feat/inf05/bases-datos/ms12-redis-cache`). ms13 ya reenvía tal cual todo lo que llega a ese canal, así que **no cambia el código**: solo se documenta el tipo nuevo en `contratos.md`.
