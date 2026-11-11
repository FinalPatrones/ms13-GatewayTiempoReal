package eventos

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Cola de ms13 en /soporte. La crea inf05 con sus enlaces y su DLQ; ms13 no
// declara topología.
const Cola = "ms13.eventos"

// Config del consumidor.
type Config struct {
	URL string
	// Prefetch: mensajes sin confirmar a la vez.
	Prefetch int
	// Intentos de publicar en db04 antes de mandar el evento a la DLQ.
	Intentos int
	// Espera antes del segundo intento; se duplica en cada uno.
	Espera time.Duration
	// Reconexion: espera antes de volver a conectar con inf02.
	Reconexion time.Duration
}

// Consumidor de ms13.eventos.
type Consumidor struct {
	cfg Config
	pub Publicador
	log *slog.Logger

	parada  chan struct{}
	detener sync.Once
}

// NuevoConsumidor con valores por defecto para lo que no venga en cfg.
func NuevoConsumidor(cfg Config, pub Publicador, log *slog.Logger) *Consumidor {
	if cfg.Prefetch <= 0 {
		cfg.Prefetch = 50
	}
	if cfg.Intentos <= 0 {
		cfg.Intentos = 3
	}
	if cfg.Espera <= 0 {
		cfg.Espera = 200 * time.Millisecond
	}
	if cfg.Reconexion <= 0 {
		cfg.Reconexion = 5 * time.Second
	}
	return &Consumidor{cfg: cfg, pub: pub, log: log, parada: make(chan struct{})}
}

// Detener termina Ejecutar (se puede llamar varias veces).
func (c *Consumidor) Detener() {
	c.detener.Do(func() { close(c.parada) })
}

// Ejecutar consume hasta Detener; si inf02 se cae o la cola no existe, vuelve a
// intentar cada cfg.Reconexion.
func (c *Consumidor) Ejecutar() {
	for {
		err := c.sesion()
		select {
		case <-c.parada:
			return
		default:
		}
		c.log.Warn("consumidor de ms13.eventos detenido; nuevo intento", "error", err, "espera", c.cfg.Reconexion)
		select {
		case <-c.parada:
			return
		case <-time.After(c.cfg.Reconexion):
		}
	}
}

// sesion conecta, consume y vuelve cuando se cierra la conexión o se detiene.
func (c *Consumidor) sesion() error {
	conexion, err := amqp.Dial(c.cfg.URL)
	if err != nil {
		return err
	}
	defer func() { _ = conexion.Close() }()
	canal, err := conexion.Channel()
	if err != nil {
		return err
	}
	if err := canal.Qos(c.cfg.Prefetch, 0, false); err != nil {
		return err
	}
	entregas, err := canal.Consume(Cola, "ms13", false, false, false, false, nil)
	if err != nil {
		return err
	}
	c.log.Info("consumiendo ms13.eventos en /soporte")
	cerrada := conexion.NotifyClose(make(chan *amqp.Error, 1))
	fin := make(chan struct{})
	go func() {
		select {
		case <-c.parada:
			_ = conexion.Close() // cierra entregas y termina Atender
		case <-fin:
		}
	}()
	c.Atender(entregas)
	close(fin)
	if e := <-cerrada; e != nil {
		return e
	}
	return errors.New("se cerró la conexión con inf02")
}

// Acuse es la parte de una entrega AMQP que confirma o rechaza (para las pruebas).
type Acuse interface {
	Ack(multiple bool) error
	Nack(multiple, requeue bool) error
}

// Atender procesa las entregas hasta que se cierre el canal.
func (c *Consumidor) Atender(entregas <-chan amqp.Delivery) {
	for e := range entregas {
		c.Procesar(e.Body, e.MessageId, e)
	}
}

// Procesar traduce el evento, lo publica en db04 y lo confirma. Un evento
// inválido va directo a la DLQ (nack sin reencolar); si db04 falla se reintenta
// con espera creciente y luego también va a la DLQ. Lo que no le interesa a
// ms13 se confirma sin más.
func (c *Consumidor) Procesar(cuerpo []byte, id string, acuse Acuse) {
	m, ok, err := Traducir(cuerpo)
	if err != nil {
		c.log.Warn("evento descartado a la DLQ", "message_id", id, "error", err)
		_ = acuse.Nack(false, false)
		return
	}
	if !ok {
		_ = acuse.Ack(false)
		return
	}
	espera := c.cfg.Espera
	for intento := 1; ; intento++ {
		ctx, cancelar := context.WithTimeout(context.Background(), 5*time.Second)
		err = c.pub.Publicar(ctx, m.Canal, m.Datos)
		cancelar()
		if err == nil {
			_ = acuse.Ack(false)
			return
		}
		if intento >= c.cfg.Intentos {
			break
		}
		c.log.Warn("no se pudo publicar en db04; se reintenta", "message_id", id, "intento", intento, "error", err)
		select {
		case <-c.parada:
			_ = acuse.Nack(false, true) // al apagar se devuelve a la cola
			return
		case <-time.After(espera):
		}
		espera *= 2
	}
	c.log.Error("evento enviado a la DLQ: db04 no respondió", "message_id", id, "error", err)
	_ = acuse.Nack(false, false)
}
