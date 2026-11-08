package salud

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"
)

type cierre struct{ err error }

func (c cierre) Close() error { return c.err }

func marcadorQueResponde(err error) Marcador {
	return func(string, amqp.Config) (io.Closer, error) {
		if err != nil {
			return nil, err
		}
		return cierre{}, nil
	}
}

func TestRevisarTodoOK(t *testing.T) {
	mr := miniredis.RunT(t)
	cliente := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = cliente.Close() }()
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"keys":[{"kty":"RSA","kid":"k1"}]}`))
	}))
	defer jwks.Close()

	r := Revisar(context.Background(), time.Second, []Chequeo{
		Redis("db04", cliente),
		RabbitMQ("inf02", "amqp://u:p@inf02:5672/%2Fsoporte", marcadorQueResponde(nil)),
		JWKS("ms01-jwks", jwks.URL, jwks.Client()),
	})
	if r.Servicio != "ms13" || r.Estado != OK || len(r.Dependencias) != 3 {
		t.Fatalf("reporte: %+v", r)
	}
	for nombre, res := range r.Dependencias {
		if res.Estado != OK {
			t.Errorf("%s: %+v", nombre, res)
		}
	}
}

func TestRevisarDegradado(t *testing.T) {
	mr := miniredis.RunT(t)
	cliente := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	defer func() { _ = cliente.Close() }()
	mr.Close()

	r := Revisar(context.Background(), 200*time.Millisecond, []Chequeo{
		Redis("db04", cliente),
		Redis("db05", nil),
		RabbitMQ("inf02", "", nil),
		RabbitMQ("inf02-rechazo", "amqp://u:clave-secreta@inf02/x",
			marcadorQueResponde(&amqp.Error{Code: 403, Reason: "ACCESS_REFUSED"})),
		RabbitMQ("inf02-red", "amqp://u:clave-secreta@inf02/x", marcadorQueResponde(errors.New("dial tcp: clave-secreta"))),
		RabbitMQ("inf02-cierre", "amqp://inf02", func(string, amqp.Config) (io.Closer, error) {
			return cierre{err: errors.New("cierre fallido")}, nil
		}),
	})
	if r.Estado != "degradado" {
		t.Fatalf("estado: %+v", r)
	}
	esperado := map[string]string{
		"db04": Error, "db05": SinConfigurar, "inf02": SinConfigurar, "inf02-rechazo": Error, "inf02-red": Error,
		"inf02-cierre": Error,
	}
	for nombre, estado := range esperado {
		if got := r.Dependencias[nombre]; got.Estado != estado {
			t.Errorf("%s: %+v (se esperaba %s)", nombre, got, estado)
		}
	}
	if got := r.Dependencias["inf02-rechazo"].Detalle; !strings.Contains(got, "ACCESS_REFUSED") {
		t.Errorf("detalle del rechazo: %q", got)
	}
	for nombre, res := range r.Dependencias {
		if strings.Contains(res.Detalle, "clave-secreta") {
			t.Errorf("%s filtra la clave: %q", nombre, res.Detalle)
		}
	}
}

func TestJWKSFallos(t *testing.T) {
	casos := map[string]http.HandlerFunc{
		"respondió 500": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"sin llaves":    func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"keys":[]}`)) },
		"sin llaves ":   func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`no es json`)) },
	}
	for esperado, manejador := range casos {
		s := httptest.NewServer(manejador)
		err := JWKS("ms01-jwks", s.URL, s.Client()).Revisar(context.Background())
		s.Close()
		if err == nil || err.Error() != strings.TrimSpace(esperado) {
			t.Errorf("%q: %v", esperado, err)
		}
	}
	if err := JWKS("x", "http://127.0.0.1:1/jwks", http.DefaultClient).Revisar(context.Background()); err == nil {
		t.Error("sin servidor debía fallar")
	}
	if err := JWKS("x", "://mal", http.DefaultClient).Revisar(context.Background()); err == nil {
		t.Error("URL inválida debía fallar")
	}
}

func TestMarcadorAMQPSinServidor(t *testing.T) {
	err := RabbitMQ("inf02", "amqp://u:p@127.0.0.1:1/%2Fsoporte", MarcadorAMQP).Revisar(context.Background())
	if err == nil || err.Error() != "no se pudo conectar" {
		t.Fatalf("error: %v", err)
	}
}
