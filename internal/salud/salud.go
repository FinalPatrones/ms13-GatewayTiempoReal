// Package salud revisa las dependencias de ms13 (db04, db05, inf02 y el JWKS
// de ms01) para /salud. Sirve para comprobar en la VPS que ms13.datos.env
// llegó y que las redes del compose alcanzan cada servicio.
package salud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"
)

// Estados de una dependencia.
const (
	OK            = "ok"
	Error         = "error"
	SinConfigurar = "sin_configurar"
)

// Chequeo revisa una dependencia. Revisar devuelve nil si responde.
type Chequeo struct {
	Nombre  string
	Revisar func(ctx context.Context) error // nil → sin configurar
}

// Resultado de un chequeo. Detalle nunca lleva URL ni claves.
type Resultado struct {
	Estado  string `json:"estado"`
	Detalle string `json:"detalle,omitempty"`
}

// Reporte es la respuesta de /salud.
type Reporte struct {
	Servicio string `json:"servicio"`
	// Estado: "ok" si todas responden; "degradado" si alguna falla o falta.
	Estado       string               `json:"estado"`
	Dependencias map[string]Resultado `json:"dependencias"`
}

// Revisar corre todos los chequeos en paralelo, cada uno con su plazo.
func Revisar(ctx context.Context, plazo time.Duration, chequeos []Chequeo) Reporte {
	r := Reporte{Servicio: "ms13", Estado: OK, Dependencias: make(map[string]Resultado, len(chequeos))}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for _, c := range chequeos {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := Resultado{Estado: SinConfigurar}
			if c.Revisar != nil {
				cctx, cancelar := context.WithTimeout(ctx, plazo)
				defer cancelar()
				res = Resultado{Estado: OK}
				if err := c.Revisar(cctx); err != nil {
					res = Resultado{Estado: Error, Detalle: err.Error()}
				}
			}
			mu.Lock()
			defer mu.Unlock()
			r.Dependencias[c.Nombre] = res
			if res.Estado != OK {
				r.Estado = "degradado"
			}
		}()
	}
	wg.Wait()
	return r
}

// Redis hace PING. Sin cliente, la dependencia queda sin configurar.
func Redis(nombre string, cliente *redis.Client) Chequeo {
	if cliente == nil {
		return Chequeo{Nombre: nombre}
	}
	return Chequeo{Nombre: nombre, Revisar: func(ctx context.Context) error {
		if err := cliente.Ping(ctx).Err(); err != nil {
			return errors.New("no responde al PING")
		}
		return nil
	}}
}

// Marcador es la función que abre la conexión AMQP (se reemplaza en pruebas).
type Marcador func(url string, cfg amqp.Config) (io.Closer, error)

// MarcadorAMQP abre una conexión real con amqp091-go.
func MarcadorAMQP(url string, cfg amqp.Config) (io.Closer, error) {
	return amqp.DialConfig(url, cfg)
}

// RabbitMQ abre y cierra una conexión al vhost. Sin URL queda sin configurar.
func RabbitMQ(nombre, url string, marcar Marcador) Chequeo {
	if url == "" {
		return Chequeo{Nombre: nombre}
	}
	return Chequeo{Nombre: nombre, Revisar: func(ctx context.Context) error {
		plazo := 2 * time.Second
		if limite, ok := ctx.Deadline(); ok {
			plazo = time.Until(limite)
		}
		conn, err := marcar(url, amqp.Config{Dial: amqp.DefaultDial(plazo), Properties: amqp.Table{
			"connection_name": "ms13-salud",
		}})
		if err != nil {
			var amqpErr *amqp.Error
			if errors.As(err, &amqpErr) {
				return fmt.Errorf("rechazó la conexión: %s", amqpErr.Reason)
			}
			return errors.New("no se pudo conectar")
		}
		return conn.Close()
	}}
}

// JWKS pide las llaves de ms01 y exige al menos una.
func JWKS(nombre, url string, cliente *http.Client) Chequeo {
	return Chequeo{Nombre: nombre, Revisar: func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return errors.New("URL inválida")
		}
		resp, err := cliente.Do(req)
		if err != nil {
			return errors.New("no se pudo conectar")
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("respondió %d", resp.StatusCode)
		}
		var jwks struct {
			Keys []json.RawMessage `json:"keys"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&jwks); err != nil || len(jwks.Keys) == 0 {
			return errors.New("sin llaves")
		}
		return nil
	}}
}
