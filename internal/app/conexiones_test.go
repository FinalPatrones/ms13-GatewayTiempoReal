package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
)

func pedirConexiones(t *testing.T, h http.Handler, cabeceras map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/admin/conexiones", nil)
	for k, v := range cabeceras {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestConexionesSoloParaElAdministrador(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db04 := miniredis.RunT(t)
	cfg, _ := ConfigDesdeEntorno(entorno(map[string]string{
		"REDIS_CACHE_URL": "redis://" + db04.Addr() + "/0", "MS01_JWKS_URL": "http://127.0.0.1:1/jwks",
		"SALUD_TIEMPO_CHEQUEO": "200ms",
	}))
	h, cerrar, err := Construir(cfg, silencioso, marcadorOK)
	if err != nil {
		t.Fatal(err)
	}
	defer cerrar()

	if w := pedirConexiones(t, h, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("sin usuario: %d", w.Code)
	}
	if w := pedirConexiones(t, h, map[string]string{"X-Usuario-Id": "u1", "X-Usuario-Roles": "INVERSIONISTA"}); w.Code != http.StatusForbidden {
		t.Fatalf("inversionista: %d", w.Code)
	}
	w := pedirConexiones(t, h, map[string]string{"X-Usuario-Id": "u1", "X-Usuario-Roles": "OFICIAL_CUMPLIMIENTO, ADMINISTRADOR"})
	var r Conexiones
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if !r.Disponible || r.Sockets != 0 || r.Usuarios != 0 || len(r.Dependencias.Dependencias) != 4 {
		t.Fatalf("respuesta: %+v", r)
	}
}

func TestConexionesSinDb04NoDisponible(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg, _ := ConfigDesdeEntorno(entorno(map[string]string{
		"MS01_JWKS_URL": "http://127.0.0.1:1/jwks", "SALUD_TIEMPO_CHEQUEO": "200ms",
	}))
	h, cerrar, err := Construir(cfg, silencioso, marcadorOK)
	if err != nil {
		t.Fatal(err)
	}
	defer cerrar()
	w := pedirConexiones(t, h, map[string]string{"X-Usuario-Id": "u1", "X-Usuario-Roles": "ADMINISTRADOR"})
	var r Conexiones
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || w.Code != http.StatusOK || r.Disponible {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
