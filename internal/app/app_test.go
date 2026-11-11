package app

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/salud"
)

func entorno(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

var silencioso = slog.New(slog.NewTextHandler(io.Discard, nil))

type cierre struct{}

func (cierre) Close() error { return nil }

func marcadorOK(string, amqp.Config) (io.Closer, error) { return cierre{}, nil }

func TestConfigPorDefecto(t *testing.T) {
	cfg, err := ConfigDesdeEntorno(entorno(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Puerto != "8080" || cfg.JWKSURL != JWKSPorDefecto || cfg.JWTEmisor != EmisorPorDefecto ||
		cfg.RedisCacheURL != "" || cfg.RedisStateURL != "" || cfg.RabbitURL != "" || cfg.TiempoChequeo != 2*time.Second ||
		cfg.RevisionRevocacion != 10*time.Second {
		t.Fatalf("por defecto: %+v", cfg)
	}
}

func TestConfigDesdeVariables(t *testing.T) {
	cfg, err := ConfigDesdeEntorno(entorno(map[string]string{
		"PUERTO": "9000", "REDIS_CACHE_URL": "redis://:clave@db04:6379/0", "REDIS_STATE_URL": "redis://:clave@db05:6379/0",
		"RABBITMQ_URL_SOPORTE": "amqp://ms13:clave@inf02:5672/%2Fsoporte", "MS01_JWKS_URL": "https://ms01/.well-known/jwks.json",
		"MS01_JWT_EMISOR": "otro", "SALUD_TIEMPO_CHEQUEO": "500ms", "WS_REVISION_REVOCACION": "3s",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Puerto != "9000" || cfg.RedisCacheURL == "" || cfg.RabbitURL == "" || cfg.JWTEmisor != "otro" ||
		cfg.TiempoChequeo != 500*time.Millisecond || cfg.RevisionRevocacion != 3*time.Second {
		t.Fatalf("config: %+v", cfg)
	}
}

func TestConfigInvalidaNoFiltraClaves(t *testing.T) {
	for _, vars := range []map[string]string{
		{"REDIS_CACHE_URL": "http://:clave-secreta@db04"},
		{"REDIS_STATE_URL": "redis://:clave-secreta@db05:noesnumero"},
		{"RABBITMQ_URL_SOPORTE": "http://ms13:clave-secreta@inf02"},
		{"MS01_JWKS_URL": "ftp://ms01/jwks"},
		{"MS01_JWKS_URL": "http://"},
		{"SALUD_TIEMPO_CHEQUEO": "0s"},
		{"WS_REVISION_REVOCACION": "pronto"},
	} {
		_, err := ConfigDesdeEntorno(entorno(vars))
		if err == nil {
			t.Errorf("se esperaba error con %v", vars)
			continue
		}
		if strings.Contains(err.Error(), "clave-secreta") {
			t.Errorf("el error filtra la clave: %v", err)
		}
	}
}

func TestConstruirSaludConDependencias(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db04, db05 := miniredis.RunT(t), miniredis.RunT(t)
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"keys":[{"kty":"RSA"}]}`))
	}))
	defer jwks.Close()
	cfg, err := ConfigDesdeEntorno(entorno(map[string]string{
		"REDIS_CACHE_URL": "redis://" + db04.Addr() + "/0", "REDIS_STATE_URL": "redis://" + db05.Addr() + "/0",
		"RABBITMQ_URL_SOPORTE": "amqp://ms13:ms13@inf02:5672/%2Fsoporte", "MS01_JWKS_URL": jwks.URL,
	}))
	if err != nil {
		t.Fatal(err)
	}
	h, cerrar, err := Construir(cfg, silencioso, marcadorOK)
	if err != nil {
		t.Fatal(err)
	}
	defer cerrar()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/salud", nil))
	var r salud.Reporte
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if r.Estado != salud.OK || len(r.Dependencias) != 4 {
		t.Fatalf("reporte: %+v", r)
	}
}

func TestConstruirSinDependenciasRespondeDegradado(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg, _ := ConfigDesdeEntorno(entorno(map[string]string{
		"MS01_JWKS_URL": "http://127.0.0.1:1/jwks", "SALUD_TIEMPO_CHEQUEO": "200ms",
	}))
	h, cerrar, err := Construir(cfg, silencioso, salud.MarcadorAMQP)
	if err != nil {
		t.Fatal(err)
	}
	defer cerrar()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/salud", nil))
	cuerpo := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(cuerpo, `"estado":"degradado"`) ||
		!strings.Contains(cuerpo, `"db04":{"estado":"sin_configurar"}`) || !strings.Contains(cuerpo, `"ms01-jwks":{"estado":"error"`) {
		t.Fatalf("%d %s", w.Code, cuerpo)
	}
}

func TestConstruirConURLInvalida(t *testing.T) {
	for _, cfg := range []Config{
		{RedisCacheURL: "http://no-es-redis"},
		{RedisCacheURL: "redis://db04:6379/0", RedisStateURL: "http://no-es-redis"},
	} {
		if _, _, err := Construir(cfg, silencioso, marcadorOK); err == nil {
			t.Errorf("se esperaba error con %+v", cfg)
		}
	}
}
