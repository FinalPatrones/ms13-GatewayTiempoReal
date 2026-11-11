package tiemporeal_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/autenticacion"
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/tiemporeal"
)

func init() { gin.SetMode(gin.TestMode) }

var silencio = slog.New(slog.NewTextHandler(io.Discard, nil))

// validadorFalso acepta "tk-<usuario>" y vence según expira.
type validadorFalso struct{ expira time.Duration }

func (v validadorFalso) Validar(_ context.Context, token string) (autenticacion.Usuario, error) {
	switch token {
	case "inactivo":
		return autenticacion.Usuario{}, autenticacion.ErrCuentaInactiva
	case "caido":
		return autenticacion.Usuario{}, errors.New("db05 caído")
	}
	usuario, ok := strings.CutPrefix(token, "tk-")
	if !ok {
		return autenticacion.Usuario{}, autenticacion.ErrTokenInvalido
	}
	return autenticacion.Usuario{ID: usuario, Estado: "ACTIVO", Expira: time.Now().Add(v.expira)}, nil
}

// revocados: usuarios cuyo token se revocó después del handshake.
var revocados sync.Map

// Vigente falla con ErrTokenRevocado para los revocados y simula db05 caído para "db05caido".
func (validadorFalso) Vigente(_ context.Context, u autenticacion.Usuario) error {
	if u.ID == "db05caido" {
		return errors.New("db05 caído")
	}
	if _, ok := revocados.Load(u.ID); ok {
		return autenticacion.ErrTokenRevocado
	}
	return nil
}

type montaje struct {
	srv   *httptest.Server
	redis *redis.Client
	hub   *tiemporeal.Hub
}

func montar(t *testing.T, expira time.Duration) montaje {
	t.Helper()
	mr := miniredis.RunT(t)
	cliente := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	sub := tiemporeal.NuevoSuscriptorRedis(context.Background(), cliente)
	hub := tiemporeal.NuevoHub(sub, silencio)
	go hub.Ejecutar()
	r := gin.New()
	r.GET("/ws", tiemporeal.Manejador(validadorFalso{expira}, hub, tiemporeal.Config{Latido: 50 * time.Millisecond, Revision: 50 * time.Millisecond}, silencio))
	srv := httptest.NewServer(r)
	t.Cleanup(func() { srv.Close(); hub.Detener(); _ = sub.Cerrar(); _ = cliente.Close() })
	return montaje{srv: srv, redis: cliente, hub: hub}
}

// respuesta del handshake ya cerrada: código y subprotocolo elegido.
type respuesta struct {
	codigo    int
	protocolo string
}

func conectar(t *testing.T, m montaje, token string) (*websocket.Conn, respuesta, error) {
	t.Helper()
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelar()
	opciones := &websocket.DialOptions{}
	if token != "" {
		opciones.Subprotocols = []string{tiemporeal.Subprotocolo, token}
	}
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(m.srv.URL, "http")+"/ws", opciones)
	r := respuesta{}
	if resp != nil {
		r = respuesta{codigo: resp.StatusCode, protocolo: resp.Header.Get("Sec-WebSocket-Protocol")}
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
	return c, r, err
}

// esperarSuscritos espera a que el hub tenga n sockets (el registro va después del Accept).
func esperarSuscritos(t *testing.T, m montaje, n int) {
	t.Helper()
	for range 100 {
		if s, _ := m.hub.Conectados(); s == n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	s, _ := m.hub.Conectados()
	t.Fatalf("sockets = %d, se esperaban %d", s, n)
}

func TestReenviaElCanalDelUsuario(t *testing.T) {
	m := montar(t, time.Minute)
	ana, resp, err := conectar(t, m, "tk-ana")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ana.CloseNow() }()
	if resp.protocolo != tiemporeal.Subprotocolo {
		t.Errorf("subprotocolo elegido = %q", resp.protocolo)
	}
	ana2, _, err := conectar(t, m, "tk-ana")
	if err != nil {
		t.Fatal(err)
	}
	luis, _, err := conectar(t, m, "tk-luis")
	if err != nil {
		t.Fatal(err)
	}
	esperarSuscritos(t, m, 3)
	if _, usuarios := m.hub.Conectados(); usuarios != 2 {
		t.Errorf("usuarios = %d", usuarios)
	}

	m.redis.Publish(context.Background(), "usuario.ana", `{"tipo":"notificacion"}`)
	for _, c := range []*websocket.Conn{ana, ana2} {
		ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
		tipo, datos, err := c.Read(ctx)
		cancelar()
		if err != nil || tipo != websocket.MessageText || string(datos) != `{"tipo":"notificacion"}` {
			t.Fatalf("leído %q %v", datos, err)
		}
	}
	// Luis no recibe lo de Ana.
	ctx, cancelar := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelar()
	if _, _, err := luis.Read(ctx); err == nil {
		t.Error("luis recibió un mensaje ajeno")
	}

	_ = ana2.Close(websocket.StatusNormalClosure, "")
	esperarSuscritos(t, m, 1) // luis quedó cerrado por el Read con plazo; ana sigue
	_ = ana.Close(websocket.StatusNormalClosure, "")
	esperarSuscritos(t, m, 0)
}

func TestCierraAlVencerElToken(t *testing.T) {
	m := montar(t, 100*time.Millisecond)
	c, _, err := conectar(t, m, "tk-ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelar()
	_, _, err = c.Read(ctx)
	if websocket.CloseStatus(err) != tiemporeal.CierreTokenVencido {
		t.Fatalf("cierre = %v", err)
	}
}

func TestHandshakeRechazado(t *testing.T) {
	m := montar(t, time.Minute)
	for token, codigo := range map[string]int{
		"": http.StatusUnauthorized, "malo": http.StatusUnauthorized,
		"inactivo": http.StatusForbidden, "caido": http.StatusServiceUnavailable,
	} {
		_, resp, err := conectar(t, m, token)
		if err == nil || resp.codigo != codigo {
			t.Errorf("token %q: %v %v", token, resp, err)
		}
	}
}

func TestTokenDeSubprotocolos(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/ws", nil)
	r.Header.Set("Sec-WebSocket-Protocol", "acciones-ud, abc.def.ghi")
	if got := tiemporeal.TokenDeSubprotocolos(r); got != "abc.def.ghi" {
		t.Errorf("token = %q", got)
	}
	r.Header.Set("Sec-WebSocket-Protocol", "otro, abc")
	if tiemporeal.TokenDeSubprotocolos(r) != "" {
		t.Error("otro subprotocolo no lleva token")
	}
}

// suscriptorFalla no puede suscribir (db04 caído).
type suscriptorFalla struct{ mensajes chan tiemporeal.Mensaje }

func (s suscriptorFalla) Suscribir(context.Context, string) error   { return errors.New("db04 caído") }
func (s suscriptorFalla) Desuscribir(context.Context, string) error { return errors.New("db04 caído") }
func (s suscriptorFalla) Mensajes() <-chan tiemporeal.Mensaje       { return s.mensajes }
func (s suscriptorFalla) Cerrar() error                             { return nil }

func TestDb04CaidoCierraElSocket(t *testing.T) {
	sub := suscriptorFalla{mensajes: make(chan tiemporeal.Mensaje)}
	hub := tiemporeal.NuevoHub(sub, silencio)
	r := gin.New()
	r.GET("/ws", tiemporeal.Manejador(validadorFalso{time.Minute}, hub, tiemporeal.Config{}, silencio))
	srv := httptest.NewServer(r)
	defer srv.Close()
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelar()
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws",
		&websocket.DialOptions{Subprotocols: []string{tiemporeal.Subprotocolo, "tk-ana"}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatalf("cierre = %v", err)
	}
	// Un mensaje de otro canal o con el suscriptor cerrado no rompe el hub.
	hecho := make(chan struct{})
	go func() { hub.Ejecutar(); close(hecho) }()
	sub.mensajes <- tiemporeal.Mensaje{Canal: "ticks.AAPL", Datos: "x"}
	hub.Detener()
	hub.Detener()
	<-hecho
	close(sub.mensajes)
	hub2 := tiemporeal.NuevoHub(sub, silencio)
	hub2.Ejecutar()
}

func TestSocketLentoDescarta(t *testing.T) {
	sub := suscriptorFalla{mensajes: make(chan tiemporeal.Mensaje, 64)}
	hub := tiemporeal.NuevoHub(memoria{sub}, silencio)
	c := tiemporeal.NuevaConexion()
	if err := hub.Registrar(context.Background(), "ana", c); err != nil {
		t.Fatal(err)
	}
	for range 40 {
		sub.mensajes <- tiemporeal.Mensaje{Canal: "usuario.ana", Datos: "x"}
	}
	close(sub.mensajes)
	hub.Ejecutar()
	if len(c.Salida) != cap(c.Salida) {
		t.Errorf("salida = %d de %d", len(c.Salida), cap(c.Salida))
	}
	hub.Quitar(context.Background(), "ana", c)
}

// memoria acepta suscripciones sin Redis.
type memoria struct{ suscriptorFalla }

func (memoria) Suscribir(context.Context, string) error   { return nil }
func (memoria) Desuscribir(context.Context, string) error { return nil }

// leerCierre lee hasta que el servidor cierre el socket y devuelve el código.
func leerCierre(t *testing.T, c *websocket.Conn) websocket.StatusCode {
	t.Helper()
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelar()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			return websocket.CloseStatus(err)
		}
	}
}

func TestCierraAlRevocarseElTokenDuranteLaConexion(t *testing.T) {
	m := montar(t, time.Minute)
	c, _, err := conectar(t, m, "tk-pedro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	esperarSuscritos(t, m, 1)
	revocados.Store("pedro", true) // logout: ms01 escribe jwt:deny:{jti}
	defer revocados.Delete("pedro")
	if cierre := leerCierre(t, c); cierre != tiemporeal.CierreSesionRevocada {
		t.Fatalf("cierre = %v", cierre)
	}
	esperarSuscritos(t, m, 0)
}

func TestDb05CaidoNoCierraElSocket(t *testing.T) {
	m := montar(t, time.Minute)
	c, _, err := conectar(t, m, "tk-db05caido")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	esperarSuscritos(t, m, 1)
	time.Sleep(200 * time.Millisecond) // varias revisiones fallidas
	m.redis.Publish(context.Background(), "usuario.db05caido", `{"tipo":"saldo"}`)
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelar()
	if _, datos, err := c.Read(ctx); err != nil || string(datos) != `{"tipo":"saldo"}` {
		t.Fatalf("leído %q %v", datos, err)
	}
}

func TestSesionCerrarCierraSoloLosSocketsDelUsuario(t *testing.T) {
	m := montar(t, time.Minute)
	ana, _, err := conectar(t, m, "tk-ana")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ana.CloseNow() }()
	luis, _, err := conectar(t, m, "tk-luis")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = luis.CloseNow() }()
	esperarSuscritos(t, m, 2)

	m.redis.Publish(context.Background(), "usuario.ana", `{"tipo":"`+tiemporeal.TipoCerrarSesion+`","datos":{}}`)
	if cierre := leerCierre(t, ana); cierre != tiemporeal.CierreSesionRevocada {
		t.Fatalf("cierre de ana = %v", cierre)
	}
	esperarSuscritos(t, m, 1)
	// Luis sigue conectado y recibe lo suyo.
	m.redis.Publish(context.Background(), "usuario.luis", `{"tipo":"alerta"}`)
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelar()
	if _, datos, err := luis.Read(ctx); err != nil || string(datos) != `{"tipo":"alerta"}` {
		t.Fatalf("luis leyó %q %v", datos, err)
	}
}
