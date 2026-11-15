package app

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/salud"
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/tiemporeal"
)

// Conexiones es la respuesta de GET /admin/conexiones (UI-ADM-08).
type Conexiones struct {
	// Disponible es falso si /ws no puede atender (sin db04).
	Disponible   bool          `json:"disponible"`
	Sockets      int           `json:"sockets"`
	Usuarios     int           `json:"usuarios"`
	Dependencias salud.Reporte `json:"dependencias"`
	ConsultadoEn time.Time     `json:"consultadoEn"`
}

// manejadorConexiones atiende GET /admin/conexiones: cuántos WebSocket hay abiertos,
// de cuántos usuarios, y el estado de db04, db05, inf02 y el JWKS de ms01. inf01
// valida el JWT y pasa X-Usuario-Id y X-Usuario-Roles; solo entra el ADMINISTRADOR.
func manejadorConexiones(hub *tiemporeal.Hub, plazo time.Duration, chequeos []salud.Chequeo) gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.TrimSpace(c.GetHeader("X-Usuario-Id")) == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "sin_sesion", "mensaje": "falta el usuario autenticado"})
			return
		}
		if !tieneRol(c.GetHeader("X-Usuario-Roles"), "ADMINISTRADOR") {
			c.JSON(http.StatusForbidden, gin.H{"error": "prohibido", "mensaje": "solo el administrador"})
			return
		}
		r := Conexiones{
			Disponible:   hub != nil,
			Dependencias: salud.Revisar(c.Request.Context(), plazo, chequeos),
			ConsultadoEn: time.Now().UTC(),
		}
		if hub != nil {
			r.Sockets, r.Usuarios = hub.Conectados()
		}
		c.JSON(http.StatusOK, r)
	}
}

func tieneRol(roles, buscado string) bool {
	for _, r := range strings.Split(roles, ",") {
		if strings.TrimSpace(r) == buscado {
			return true
		}
	}
	return false
}
