// Package eventos consume la cola ms13.eventos (inf02, vhost /soporte) y pasa
// cada evento al canal usuario.{id} de db04, donde la instancia de ms13 que
// tenga el socket del usuario lo entrega (paquete tiemporeal). No tiene lógica
// de negocio: solo elige el tipo del mensaje y el usuario destino.
//
//	OrdenEstadoCambiado (ms04)                      → orden.estado
//	SaldoActualizado, PortafolioActualizado (ms06)  → saldo
//	AlertaDisparada (ms07)                          → alerta
//	UsuarioEstadoCambiado (ms01)                    → sesion.cerrar (interno: cierra los sockets)
//
// El mensaje es {"tipo", "datos"} y datos es el evento tal como llegó (sobre
// plano: eventId, tipo, ocurridoEn y los campos del evento).
package eventos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/redis/go-redis/v9"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/tiemporeal"
)

// Tipos de mensaje que recibe el navegador.
const (
	MensajeOrden  = "orden.estado"
	MensajeSaldo  = "saldo"
	MensajeAlerta = "alerta"
)

// mensajePorEvento traduce el tipo del evento al tipo del mensaje del socket.
var mensajePorEvento = map[string]string{
	"OrdenEstadoCambiado":   MensajeOrden,
	"SaldoActualizado":      MensajeSaldo,
	"PortafolioActualizado": MensajeSaldo,
	"AlertaDisparada":       MensajeAlerta,
	"UsuarioEstadoCambiado": tiemporeal.TipoCerrarSesion,
}

// ErrInvalido: el cuerpo no es un evento utilizable; va a la DLQ sin reintentos.
var ErrInvalido = errors.New("evento inválido")

var patronUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Mensaje listo para publicar en db04.
type Mensaje struct {
	Canal string
	Datos []byte
}

// Traducir arma el mensaje del socket. Devuelve ok=false si el evento no le
// interesa a ms13 (la cola solo enlaza los de la tabla, pero no se asume).
func Traducir(cuerpo []byte) (m Mensaje, ok bool, err error) {
	var sobre struct {
		EventID   string `json:"eventId"`
		Tipo      string `json:"tipo"`
		UsuarioID string `json:"usuarioId"`
	}
	if err := json.Unmarshal(cuerpo, &sobre); err != nil {
		return Mensaje{}, false, fmt.Errorf("%w: el cuerpo no es un objeto JSON", ErrInvalido)
	}
	if sobre.Tipo == "" {
		return Mensaje{}, false, fmt.Errorf("%w: falta tipo", ErrInvalido)
	}
	tipo, conocido := mensajePorEvento[sobre.Tipo]
	if !conocido {
		return Mensaje{}, false, nil
	}
	if !patronUUID.MatchString(sobre.UsuarioID) {
		// Sin usuario no hay a quién entregarlo, y un id arbitrario armaría otro canal.
		return Mensaje{}, false, fmt.Errorf("%w: %s sin usuarioId válido", ErrInvalido, sobre.Tipo)
	}
	datos, err := json.Marshal(struct {
		Tipo  string          `json:"tipo"`
		Datos json.RawMessage `json:"datos"`
	}{tipo, cuerpo})
	if err != nil {
		return Mensaje{}, false, fmt.Errorf("%w: %w", ErrInvalido, err)
	}
	canal := tiemporeal.PrefijoUsuario + strings.ToLower(sobre.UsuarioID)
	return Mensaje{Canal: canal, Datos: datos}, true, nil
}

// Publicador es el puerto hacia el Pub/Sub de db04.
type Publicador interface {
	Publicar(ctx context.Context, canal string, datos []byte) error
}

// PublicadorRedis publica con PUBLISH en db04.
type PublicadorRedis struct{ Cliente redis.UniversalClient }

// Publicar envía el mensaje al canal.
func (p PublicadorRedis) Publicar(ctx context.Context, canal string, datos []byte) error {
	return p.Cliente.Publish(ctx, canal, datos).Err()
}
