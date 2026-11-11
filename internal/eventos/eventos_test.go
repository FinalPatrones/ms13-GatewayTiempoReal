package eventos_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/autenticacion"
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/eventos"
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/tiemporeal"
)

func init() { gin.SetMode(gin.TestMode) }

var silencio = slog.New(slog.NewTextHandler(io.Discard, nil))

const (
	ana  = "8f14e45f-ceea-467f-a0e5-6f2b2c1d9e01"
	luis = "1c9a2b3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
)

func evento(tipo, usuario string, extra string) []byte {
	return []byte(`{"eventId":"5b0c7a7e-3f7e-4a43-9c0e-2d7a1c4f9a10","tipo":"` + tipo + `","version":1,` +
		`"productor":"ms06","ocurridoEn":"2026-11-09T15:00:02.418Z","usuarioId":"` + usuario + `"` + extra + `}`)
}

func TestTraducir(t *testing.T) {
	casos := map[string]string{
		"OrdenEstadoCambiado":   eventos.MensajeOrden,
		"SaldoActualizado":      eventos.MensajeSaldo,
		"PortafolioActualizado": eventos.MensajeSaldo,
		"AlertaDisparada":       eventos.MensajeAlerta,
		"UsuarioEstadoCambiado": tiemporeal.TipoCerrarSesion,
	}
	for tipoEvento, tipoMensaje := range casos {
		cuerpo := evento(tipoEvento, strings.ToUpper(ana), `,"disponible":"10.50"`)
		m, ok, err := eventos.Traducir(cuerpo)
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", tipoEvento, ok, err)
		}
		if m.Canal != "usuario."+ana {
			t.Errorf("%s: canal %q (el id va en minúscula)", tipoEvento, m.Canal)
		}
		var leido struct {
			Tipo  string         `json:"tipo"`
			Datos map[string]any `json:"datos"`
		}
		if err := json.Unmarshal(m.Datos, &leido); err != nil {
			t.Fatal(err)
		}
		if leido.Tipo != tipoMensaje || leido.Datos["tipo"] != tipoEvento || leido.Datos["disponible"] != "10.50" {
			t.Errorf("%s: mensaje %s", tipoEvento, m.Datos)
		}
	}
}

func TestTraducirIgnoraOInvalida(t *testing.T) {
	if _, ok, err := eventos.Traducir(evento("OrdenCreada", ana, "")); ok || err != nil {
		t.Errorf("evento ajeno: %v %v", ok, err)
	}
	for nombre, cuerpo := range map[string]string{
		"no json":          "<xml/>",
		"arreglo":          "[1]",
		"sin tipo":         `{"usuarioId":"` + ana + `"}`,
		"sin usuario":      `{"tipo":"SaldoActualizado"}`,
		"usuario no uuid":  `{"tipo":"SaldoActualizado","usuarioId":"*"}`,
		"usuario con ruta": `{"tipo":"AlertaDisparada","usuarioId":"` + ana + `.x"}`,
	} {
		if _, _, err := eventos.Traducir([]byte(cuerpo)); !errors.Is(err, eventos.ErrInvalido) {
			t.Errorf("%s: %v", nombre, err)
		}
	}
}

// publicadorFalso falla las primeras `fallas` veces.
type publicadorFalso struct {
	mu        sync.Mutex
	fallas    int
	llamadas  int
	publicado []eventos.Mensaje
}

func (p *publicadorFalso) Publicar(_ context.Context, canal string, datos []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.llamadas++
	if p.llamadas <= p.fallas {
		return errors.New("db04 caído")
	}
	p.publicado = append(p.publicado, eventos.Mensaje{Canal: canal, Datos: datos})
	return nil
}

// acuse registra cómo terminó una entrega. También sirve de amqp.Acknowledger.
type acuse struct {
	mu        sync.Mutex
	ack, nack int
	reencolar bool
}

func (a *acuse) Ack(bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ack++
	return nil
}

func (a *acuse) Nack(_, reencolar bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nack++
	a.reencolar = reencolar
	return nil
}

func (a *acuse) Reject(_ uint64, reencolar bool) error { return a.Nack(false, reencolar) }

// Acknowledger de amqp091 (recibe la etiqueta de entrega).
type acknowledger struct{ *acuse }

func (a acknowledger) Ack(_ uint64, multiple bool) error { return a.acuse.Ack(multiple) }
func (a acknowledger) Nack(_ uint64, multiple, reencolar bool) error {
	return a.acuse.Nack(multiple, reencolar)
}

func rapido(pub eventos.Publicador) *eventos.Consumidor {
	return eventos.NuevoConsumidor(eventos.Config{Espera: time.Millisecond, Reconexion: 10 * time.Millisecond}, pub, silencio)
}

func TestProcesar(t *testing.T) {
	casos := []struct {
		nombre    string
		cuerpo    []byte
		fallas    int
		ack, nack int
		publicado int
	}{
		{"se publica y confirma", evento("SaldoActualizado", ana, ""), 0, 1, 0, 1},
		{"db04 se recupera al segundo intento", evento("AlertaDisparada", ana, ""), 1, 1, 0, 1},
		{"db04 no responde: a la DLQ", evento("OrdenEstadoCambiado", ana, ""), 9, 0, 1, 0},
		{"inválido: a la DLQ sin publicar", []byte("{"), 0, 0, 1, 0},
		{"ajeno: se confirma sin publicar", evento("OrdenCreada", ana, ""), 0, 1, 0, 0},
	}
	for _, c := range casos {
		pub := &publicadorFalso{fallas: c.fallas}
		a := &acuse{}
		rapido(pub).Procesar(c.cuerpo, "m-1", a)
		if a.ack != c.ack || a.nack != c.nack || a.reencolar || len(pub.publicado) != c.publicado {
			t.Errorf("%s: ack=%d nack=%d reencolar=%v publicado=%d", c.nombre, a.ack, a.nack, a.reencolar,
				len(pub.publicado))
		}
	}
}

func TestProcesarAlApagarDevuelveALaCola(t *testing.T) {
	c := eventos.NuevoConsumidor(eventos.Config{Espera: time.Hour}, &publicadorFalso{fallas: 9}, silencio)
	c.Detener()
	a := &acuse{}
	c.Procesar(evento("SaldoActualizado", ana, ""), "m-1", a)
	if a.nack != 1 || !a.reencolar {
		t.Errorf("nack=%d reencolar=%v", a.nack, a.reencolar)
	}
}

func TestAtenderEntregas(t *testing.T) {
	pub := &publicadorFalso{}
	a := &acuse{}
	entregas := make(chan amqp.Delivery, 2)
	entregas <- amqp.Delivery{Acknowledger: acknowledger{a}, Body: evento("SaldoActualizado", ana, "")}
	entregas <- amqp.Delivery{Acknowledger: acknowledger{a}, Body: []byte("x")}
	close(entregas)
	rapido(pub).Atender(entregas)
	if a.ack != 1 || a.nack != 1 || len(pub.publicado) != 1 {
		t.Errorf("ack=%d nack=%d publicado=%d", a.ack, a.nack, len(pub.publicado))
	}
}

func TestEjecutarSinInf02ReintentaHastaDetener(t *testing.T) {
	c := eventos.NuevoConsumidor(eventos.Config{URL: "amqp://ms13:ms13@127.0.0.1:1/%2Fsoporte",
		Reconexion: 10 * time.Millisecond}, &publicadorFalso{}, silencio)
	hecho := make(chan struct{})
	go func() { c.Ejecutar(); close(hecho) }()
	time.Sleep(50 * time.Millisecond)
	c.Detener()
	c.Detener()
	select {
	case <-hecho:
	case <-time.After(2 * time.Second):
		t.Fatal("Ejecutar no terminó")
	}
}

// ------------------------------------------------------------ de punta a punta

// validador acepta "tk-<usuario>".
type validador struct{}

func (validador) Validar(_ context.Context, token string) (autenticacion.Usuario, error) {
	u, ok := strings.CutPrefix(token, "tk-")
	if !ok {
		return autenticacion.Usuario{}, autenticacion.ErrTokenInvalido
	}
	return autenticacion.Usuario{ID: u, Expira: time.Now().Add(time.Minute)}, nil
}

func (validador) Vigente(context.Context, autenticacion.Usuario) error { return nil }

type montaje struct {
	url   string
	redis *redis.Client
	hub   *tiemporeal.Hub
}

func montar(t *testing.T) montaje {
	t.Helper()
	mr := miniredis.RunT(t)
	cliente := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	sub := tiemporeal.NuevoSuscriptorRedis(context.Background(), cliente)
	hub := tiemporeal.NuevoHub(sub, silencio)
	go hub.Ejecutar()
	r := gin.New()
	r.GET("/ws", tiemporeal.Manejador(validador{}, hub, tiemporeal.Config{}, silencio))
	srv := httptest.NewServer(r)
	t.Cleanup(func() { srv.Close(); hub.Detener(); _ = sub.Cerrar(); _ = cliente.Close() })
	return montaje{url: "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws", redis: cliente, hub: hub}
}

func conectar(t *testing.T, m montaje, usuario string) *websocket.Conn {
	t.Helper()
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelar()
	c, resp, err := websocket.Dial(ctx, m.url, &websocket.DialOptions{
		Subprotocols: []string{tiemporeal.Subprotocolo, "tk-" + usuario}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func esperarSockets(t *testing.T, m montaje, n int) {
	t.Helper()
	for range 100 {
		if s, _ := m.hub.Conectados(); s == n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no se llegó a %d sockets", n)
}

// Dos usuarios conectados: cada evento llega solo al socket de su dueño, en menos de 1 s.
func TestEventoLlegaSoloAlSocketDeSuDueno(t *testing.T) {
	m := montar(t)
	socketAna, socketLuis := conectar(t, m, ana), conectar(t, m, luis)
	esperarSockets(t, m, 2)
	consumidor := rapido(eventos.PublicadorRedis{Cliente: m.redis})

	inicio := time.Now()
	a := &acuse{}
	consumidor.Procesar(evento("OrdenEstadoCambiado", ana, `,"estadoNuevo":"EJECUTADA"`), "m-1", a)
	consumidor.Procesar(evento("SaldoActualizado", luis, `,"disponible":"99.00"`), "m-2", a)
	if a.ack != 2 {
		t.Fatalf("ack = %d", a.ack)
	}

	leer := func(c *websocket.Conn) string {
		ctx, cancelar := context.WithTimeout(context.Background(), time.Second)
		defer cancelar()
		_, datos, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return string(datos)
	}
	if got := leer(socketAna); !strings.Contains(got, `"tipo":"orden.estado"`) || !strings.Contains(got, "EJECUTADA") {
		t.Errorf("ana recibió %s", got)
	}
	if got := leer(socketLuis); !strings.Contains(got, `"tipo":"saldo"`) || !strings.Contains(got, "99.00") {
		t.Errorf("luis recibió %s", got)
	}
	if d := time.Since(inicio); d > time.Second {
		t.Errorf("tardó %v", d)
	}
	// Ninguno recibe lo del otro.
	for _, c := range []*websocket.Conn{socketAna, socketLuis} {
		ctx, cancelar := context.WithTimeout(context.Background(), 150*time.Millisecond)
		if _, datos, err := c.Read(ctx); err == nil {
			t.Errorf("mensaje ajeno: %s", datos)
		}
		cancelar()
	}
}

func TestUsuarioEstadoCambiadoCierraSusSockets(t *testing.T) {
	m := montar(t)
	socketAna, socketLuis := conectar(t, m, ana), conectar(t, m, luis)
	esperarSockets(t, m, 2)
	rapido(eventos.PublicadorRedis{Cliente: m.redis}).Procesar(
		evento("UsuarioEstadoCambiado", ana, `,"estadoNuevo":"INACTIVO"`), "m-1", &acuse{})
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelar()
	if _, _, err := socketAna.Read(ctx); websocket.CloseStatus(err) != tiemporeal.CierreSesionRevocada {
		t.Fatalf("cierre = %v", err)
	}
	esperarSockets(t, m, 1)
	_ = socketLuis.Close(websocket.StatusNormalClosure, "")
}

// Con RABBITMQ_URL_PRUEBA (por ejemplo amqp://guest:guest@localhost:5672/%2F) se
// prueba contra un RabbitMQ real: la cola ms13.eventos se declara aquí porque
// en la VPS la crea inf05.
func TestConRabbitMQReal(t *testing.T) {
	url := os.Getenv("RABBITMQ_URL_PRUEBA")
	if url == "" {
		t.Skip("sin RABBITMQ_URL_PRUEBA")
	}
	conexion, err := amqp.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conexion.Close() }()
	canal, err := conexion.Channel()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := canal.QueueDeclare(eventos.Cola, true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	_, _ = canal.QueuePurge(eventos.Cola, false)

	pub := &publicadorFalso{}
	c := eventos.NuevoConsumidor(eventos.Config{URL: url, Reconexion: 50 * time.Millisecond}, pub, silencio)
	go c.Ejecutar()
	defer c.Detener()
	err = canal.PublishWithContext(context.Background(), "", eventos.Cola, false, false,
		amqp.Publishing{ContentType: "application/json", Body: evento("SaldoActualizado", ana, "")})
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		pub.mu.Lock()
		n := len(pub.publicado)
		pub.mu.Unlock()
		if n == 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("el evento no llegó a db04")
}
