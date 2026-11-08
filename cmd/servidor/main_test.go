package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"
)

var silencioso = slog.New(slog.NewTextHandler(io.Discard, nil))

func puertoLibre(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

func TestEjecutarSirveYApagaEnOrden(t *testing.T) {
	puerto := puertoLibre(t)
	ctx, cancelar := context.WithCancel(context.Background())
	termino := make(chan error, 1)
	go func() {
		termino <- ejecutar(ctx, silencioso, func(k string) string {
			if k == "PUERTO" {
				return puerto
			}
			return ""
		})
	}()

	var resp *http.Response
	var err error
	for range 50 {
		resp, err = http.Get("http://127.0.0.1:" + puerto + "/salud")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("salud: %d", resp.StatusCode)
	}

	cancelar()
	select {
	case err := <-termino:
		if err != nil {
			t.Fatalf("apagado: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no se apagó")
	}
}

func TestEjecutarConConfiguracionInvalida(t *testing.T) {
	err := ejecutar(context.Background(), silencioso, func(k string) string {
		if k == "MS01_JWKS_URL" {
			return "ftp://x"
		}
		return ""
	})
	if err == nil {
		t.Fatal("se esperaba error")
	}
	err = ejecutar(context.Background(), silencioso, func(k string) string {
		if k == "REDIS_CACHE_URL" {
			return "redis://db04:6379/0/extra/x"
		}
		return ""
	})
	if err == nil {
		t.Fatal("se esperaba error de Redis")
	}
}

func TestEjecutarPuertoOcupado(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	puerto := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	err = ejecutar(context.Background(), silencioso, func(k string) string {
		if k == "PUERTO" {
			return puerto
		}
		return ""
	})
	if err == nil {
		t.Fatal("con el puerto ocupado debía fallar")
	}
}
