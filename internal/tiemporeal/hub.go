// Package tiemporeal es el WebSocket /ws de ms13: registra los sockets de cada
// usuario y les reenvía lo que llega al canal usuario.{id} de db04 (Redis
// Pub/Sub). Lo publican ms08 (avisos) y el consumidor de eventos de ms13
// (órdenes, saldo y alertas; ver el paquete eventos). Se suscribe a un canal
// solo mientras el usuario tenga al menos un socket abierto en esta instancia.
package tiemporeal

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"

	"github.com/redis/go-redis/v9"
)

// PrefijoUsuario del canal de cada usuario en db04.
const PrefijoUsuario = "usuario."

// TipoCerrarSesion es un mensaje interno de usuario.{id}: no se reenvía al
// navegador, sino que cierra los sockets del usuario (en la instancia que los
// tenga). Lo publica el consumidor de eventos con UsuarioEstadoCambiado.
const TipoCerrarSesion = "sesion.cerrar"

// Mensaje recibido de un canal.
type Mensaje struct {
	Canal string
	Datos string
}

// Suscriptor es el puerto hacia el Pub/Sub de db04.
type Suscriptor interface {
	Suscribir(ctx context.Context, canal string) error
	Desuscribir(ctx context.Context, canal string) error
	Mensajes() <-chan Mensaje
	Cerrar() error
}

// SuscriptorRedis usa una sola conexión PubSub de go-redis para todos los canales.
type SuscriptorRedis struct {
	pubsub   *redis.PubSub
	mensajes chan Mensaje
}

// NuevoSuscriptorRedis abre la conexión PubSub (sin canales todavía).
func NuevoSuscriptorRedis(ctx context.Context, cliente redis.UniversalClient) *SuscriptorRedis {
	s := &SuscriptorRedis{pubsub: cliente.Subscribe(ctx), mensajes: make(chan Mensaje, 256)}
	go func() {
		defer close(s.mensajes)
		for m := range s.pubsub.Channel() {
			s.mensajes <- Mensaje{Canal: m.Channel, Datos: m.Payload}
		}
	}()
	return s
}

// Suscribir agrega un canal.
func (s *SuscriptorRedis) Suscribir(ctx context.Context, canal string) error {
	return s.pubsub.Subscribe(ctx, canal)
}

// Desuscribir quita un canal.
func (s *SuscriptorRedis) Desuscribir(ctx context.Context, canal string) error {
	return s.pubsub.Unsubscribe(ctx, canal)
}

// Mensajes de todos los canales suscritos.
func (s *SuscriptorRedis) Mensajes() <-chan Mensaje { return s.mensajes }

// Cerrar la conexión PubSub.
func (s *SuscriptorRedis) Cerrar() error { return s.pubsub.Close() }

// Conexion es la cola de salida de un socket.
type Conexion struct {
	Salida chan []byte
	// Revocada recibe una señal cuando hay que cerrar el socket (sesión revocada).
	Revocada chan struct{}
}

// NuevaConexion con un buffer de salida; si se llena, se descartan mensajes.
func NuevaConexion() *Conexion {
	return &Conexion{Salida: make(chan []byte, 32), Revocada: make(chan struct{}, 1)}
}

// Hub reparte los mensajes de usuario.{id} entre los sockets del usuario.
type Hub struct {
	sub Suscriptor
	log *slog.Logger

	mu         sync.Mutex
	conexiones map[string]map[*Conexion]struct{}

	parada  chan struct{}
	detener sync.Once
}

// NuevoHub crea el hub.
func NuevoHub(sub Suscriptor, log *slog.Logger) *Hub {
	return &Hub{sub: sub, log: log, conexiones: map[string]map[*Conexion]struct{}{}, parada: make(chan struct{})}
}

// Registrar agrega el socket; con el primero del usuario se suscribe a su canal.
func (h *Hub) Registrar(ctx context.Context, usuario string, c *Conexion) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	propias, ok := h.conexiones[usuario]
	if !ok {
		if err := h.sub.Suscribir(ctx, PrefijoUsuario+usuario); err != nil {
			return err
		}
		propias = map[*Conexion]struct{}{}
		h.conexiones[usuario] = propias
	}
	propias[c] = struct{}{}
	return nil
}

// Quitar saca el socket; con el último del usuario se desuscribe.
func (h *Hub) Quitar(ctx context.Context, usuario string, c *Conexion) {
	h.mu.Lock()
	defer h.mu.Unlock()
	propias := h.conexiones[usuario]
	delete(propias, c)
	if len(propias) == 0 {
		delete(h.conexiones, usuario)
		if err := h.sub.Desuscribir(ctx, PrefijoUsuario+usuario); err != nil {
			h.log.Warn("no se pudo desuscribir el canal del usuario", "error", err)
		}
	}
}

// Conectados devuelve cuántos sockets y usuarios hay en esta instancia.
func (h *Hub) Conectados() (sockets, usuarios int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, propias := range h.conexiones {
		sockets += len(propias)
	}
	return sockets, len(h.conexiones)
}

// Detener termina Ejecutar (se puede llamar varias veces).
func (h *Hub) Detener() {
	h.detener.Do(func() { close(h.parada) })
}

// Ejecutar reparte mensajes hasta que se cierre el suscriptor o se llame a Detener.
func (h *Hub) Ejecutar() {
	for {
		select {
		case <-h.parada:
			return
		case m, ok := <-h.sub.Mensajes():
			if !ok {
				return
			}
			h.repartir(m)
		}
	}
}

func (h *Hub) repartir(m Mensaje) {
	usuario, ok := strings.CutPrefix(m.Canal, PrefijoUsuario)
	if !ok {
		return
	}
	var cabecera struct {
		Tipo string `json:"tipo"`
	}
	_ = json.Unmarshal([]byte(m.Datos), &cabecera)
	h.mu.Lock()
	defer h.mu.Unlock()
	if cabecera.Tipo == TipoCerrarSesion {
		for c := range h.conexiones[usuario] {
			select {
			case c.Revocada <- struct{}{}:
			default: // ya tenía la señal pendiente
			}
		}
		return
	}
	for c := range h.conexiones[usuario] {
		select {
		case c.Salida <- []byte(m.Datos):
		default:
			h.log.Warn("socket lento: se descarta un mensaje", "usuario", usuario)
		}
	}
}
