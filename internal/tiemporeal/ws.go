package tiemporeal

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/autenticacion"
)

// Subprotocolo que el cliente pide junto con el token:
// new WebSocket(url, ['acciones-ud', token]). Así el token no viaja en la URL
// (quedaría en los logs de inf01) y el navegador no puede mandar cabeceras.
const Subprotocolo = "acciones-ud"

// Códigos de cierre propios (4000–4999).
const (
	CierreTokenVencido websocket.StatusCode = 4401
)

// Validador del token del handshake.
type Validador interface {
	Validar(ctx context.Context, token string) (autenticacion.Usuario, error)
}

// Config del WebSocket.
type Config struct {
	// Origenes permitidos además del mismo host (patrones de websocket.AcceptOptions).
	Origenes []string
	// Latido: cada cuánto se manda un ping.
	Latido time.Duration
	// Ahora para calcular el vencimiento del token (pruebas).
	Ahora func() time.Time
}

// TokenDeSubprotocolos extrae el token de Sec-WebSocket-Protocol.
func TokenDeSubprotocolos(r *http.Request) string {
	var protocolos []string
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(v, ",") {
			protocolos = append(protocolos, strings.TrimSpace(p))
		}
	}
	if len(protocolos) != 2 || protocolos[0] != Subprotocolo {
		return ""
	}
	return protocolos[1]
}

// Manejador de GET /ws.
func Manejador(v Validador, h *Hub, cfg Config, log *slog.Logger) gin.HandlerFunc {
	if cfg.Ahora == nil {
		cfg.Ahora = time.Now
	}
	if cfg.Latido <= 0 {
		cfg.Latido = 30 * time.Second
	}
	return func(c *gin.Context) {
		token := TokenDeSubprotocolos(c.Request)
		if token == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "sin_token",
				"mensaje": "Abra el socket con los subprotocolos ['" + Subprotocolo + "', <access token>]."})
			return
		}
		usuario, err := v.Validar(c.Request.Context(), token)
		switch {
		case errors.Is(err, autenticacion.ErrCuentaInactiva):
			c.JSON(http.StatusForbidden, gin.H{"error": "cuenta_inactiva"})
			return
		case errors.Is(err, autenticacion.ErrTokenInvalido), errors.Is(err, autenticacion.ErrTokenRevocado):
			c.JSON(http.StatusUnauthorized, gin.H{"error": "token_invalido"})
			return
		case err != nil:
			log.Warn("no se pudo validar el token del socket", "error", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "no_disponible"})
			return
		}

		ws, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{
			Subprotocols: []string{Subprotocolo}, OriginPatterns: cfg.Origenes,
		})
		if err != nil {
			return // Accept ya respondió el error
		}
		atender(ws, usuario, h, cfg, log)
	}
}

func atender(ws *websocket.Conn, usuario autenticacion.Usuario, h *Hub, cfg Config, log *slog.Logger) {
	// El cliente no manda mensajes todavía: CloseRead atiende los pings y el cierre.
	ctx := ws.CloseRead(context.Background())
	conexion := NuevaConexion()
	if err := h.Registrar(ctx, usuario.ID, conexion); err != nil {
		log.Warn("no se pudo suscribir el canal del usuario", "error", err)
		_ = ws.Close(websocket.StatusTryAgainLater, "no disponible")
		return
	}
	defer h.Quitar(context.WithoutCancel(ctx), usuario.ID, conexion)

	// Al vencer el token se cierra: el cliente reconecta con el token renovado.
	vence := time.NewTimer(max(usuario.Expira.Sub(cfg.Ahora()), 0))
	defer vence.Stop()
	latido := time.NewTicker(cfg.Latido)
	defer latido.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-vence.C:
			_ = ws.Close(CierreTokenVencido, "token vencido")
			return
		case <-latido.C:
			pctx, cancelar := context.WithTimeout(ctx, 10*time.Second)
			err := ws.Ping(pctx)
			cancelar()
			if err != nil {
				return
			}
		case datos := <-conexion.Salida:
			wctx, cancelar := context.WithTimeout(ctx, 10*time.Second)
			err := ws.Write(wctx, websocket.MessageText, datos)
			cancelar()
			if err != nil {
				return
			}
		}
	}
}
