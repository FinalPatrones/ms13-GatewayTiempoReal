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
	// CierreTokenVencido: venció el token; el cliente reconecta con el renovado.
	CierreTokenVencido websocket.StatusCode = 4401
	// CierreSesionRevocada: logout, token revocado o cambio de estado de la cuenta.
	// El cliente renueva el token una vez y, si no puede, no vuelve a conectar.
	CierreSesionRevocada websocket.StatusCode = 4403
)

// Validador del token del handshake y de su vigencia mientras el socket sigue abierto.
type Validador interface {
	Validar(ctx context.Context, token string) (autenticacion.Usuario, error)
	Vigente(ctx context.Context, u autenticacion.Usuario) error
}

// Config del WebSocket.
type Config struct {
	// Origenes permitidos además del mismo host (patrones de websocket.AcceptOptions).
	Origenes []string
	// Latido: cada cuánto se manda un ping.
	Latido time.Duration
	// Revision: cada cuánto se vuelve a revisar en db05 que el token no esté revocado.
	Revision time.Duration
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
	if cfg.Revision <= 0 {
		cfg.Revision = 10 * time.Second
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
		atender(ws, usuario, v, h, cfg, log)
	}
}

func atender(ws *websocket.Conn, usuario autenticacion.Usuario, v Validador, h *Hub, cfg Config,
	log *slog.Logger) {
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
	revision := time.NewTicker(cfg.Revision)
	defer revision.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-vence.C:
			_ = ws.Close(CierreTokenVencido, "token vencido")
			return
		case <-conexion.Revocada:
			_ = ws.Close(CierreSesionRevocada, "sesion revocada")
			return
		case <-revision.C:
			if revocada(ctx, v, usuario, log) {
				_ = ws.Close(CierreSesionRevocada, "token revocado")
				return
			}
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

// revocada indica si el token se revocó. Si db05 no responde se deja el socket
// abierto (a lo sumo hasta que venza el token) y se registra el problema.
func revocada(ctx context.Context, v Validador, usuario autenticacion.Usuario, log *slog.Logger) bool {
	rctx, cancelar := context.WithTimeout(ctx, 5*time.Second)
	defer cancelar()
	err := v.Vigente(rctx, usuario)
	if err != nil && !errors.Is(err, autenticacion.ErrTokenRevocado) {
		log.Warn("no se pudo revisar la revocación del token del socket", "error", err)
		return false
	}
	return err != nil
}
