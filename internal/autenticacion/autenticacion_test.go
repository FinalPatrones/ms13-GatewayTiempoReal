package autenticacion_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/autenticacion"
)

const emisor = "acciones-ud-ms01"

type entorno struct {
	llave   *rsa.PrivateKey
	jwks    *httptest.Server
	pedidos atomic.Int32
	redis   *miniredis.Miniredis
	validar *autenticacion.Validador
}

func nuevoEntorno(t *testing.T) *entorno {
	t.Helper()
	llave, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	e := &entorno{llave: llave, redis: miniredis.RunT(t)}
	e.jwks = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		e.pedidos.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "EC", "kid": "otra"},
			{"kty": "RSA", "kid": "k1", "n": base64.RawURLEncoding.EncodeToString(llave.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(llave.E)).Bytes())},
		}})
	}))
	t.Cleanup(e.jwks.Close)
	cliente := redis.NewClient(&redis.Options{Addr: e.redis.Addr()})
	t.Cleanup(func() { _ = cliente.Close() })
	e.validar = autenticacion.NuevoValidador(autenticacion.NuevoJWKS(e.jwks.URL, e.jwks.Client()), emisor,
		autenticacion.RevocacionRedis{Cliente: cliente})
	return e
}

func (e *entorno) token(t *testing.T, kid string, cambios jwt.MapClaims) string {
	t.Helper()
	claims := jwt.MapClaims{
		"iss": emisor, "sub": "u-1", "jti": "j-1", "exp": time.Now().Add(15 * time.Minute).Unix(),
		"estado": "ACTIVO", "sv": 2,
	}
	for k, v := range cambios {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	tk := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tk.Header["kid"] = kid
	firmado, err := tk.SignedString(e.llave)
	if err != nil {
		t.Fatal(err)
	}
	return firmado
}

func TestTokenValido(t *testing.T) {
	e := nuevoEntorno(t)
	u, err := e.validar.Validar(context.Background(), e.token(t, "k1", nil))
	if err != nil || u.ID != "u-1" || u.Estado != "ACTIVO" || u.Expira.Before(time.Now()) {
		t.Fatalf("%+v %v", u, err)
	}
	// La llave queda en caché.
	_, _ = e.validar.Validar(context.Background(), e.token(t, "k1", nil))
	if e.pedidos.Load() != 1 {
		t.Errorf("pedidos al JWKS = %d", e.pedidos.Load())
	}
}

func TestTokensRechazados(t *testing.T) {
	e := nuevoEntorno(t)
	casos := map[string]struct {
		token string
		err   error
	}{
		"otro emisor": {e.token(t, "k1", jwt.MapClaims{"iss": "otro"}), autenticacion.ErrTokenInvalido},
		"vencido":     {e.token(t, "k1", jwt.MapClaims{"exp": time.Now().Add(-time.Minute).Unix()}), autenticacion.ErrTokenInvalido},
		"sin jti":     {e.token(t, "k1", jwt.MapClaims{"jti": nil}), autenticacion.ErrTokenInvalido},
		"kid ajeno":   {e.token(t, "k9", nil), autenticacion.ErrTokenInvalido},
		"basura":      {"no.es.jwt", autenticacion.ErrTokenInvalido},
		"inactiva":    {e.token(t, "k1", jwt.MapClaims{"estado": "INACTIVO"}), autenticacion.ErrCuentaInactiva},
	}
	for nombre, c := range casos {
		if _, err := e.validar.Validar(context.Background(), c.token); !errors.Is(err, c.err) {
			t.Errorf("%s: %v", nombre, err)
		}
	}
}

func TestRevocacionEnDb05(t *testing.T) {
	e := nuevoEntorno(t)
	_ = e.redis.Set("jwt:deny:j-1", "1")
	if _, err := e.validar.Validar(context.Background(), e.token(t, "k1", nil)); !errors.Is(err, autenticacion.ErrTokenRevocado) {
		t.Errorf("jti revocado: %v", err)
	}
	e.redis.Del("jwt:deny:j-1")
	_ = e.redis.Set("jwt:deny:usuario:u-1", "3")
	if _, err := e.validar.Validar(context.Background(), e.token(t, "k1", nil)); !errors.Is(err, autenticacion.ErrTokenRevocado) {
		t.Errorf("sv viejo: %v", err)
	}
	if _, err := e.validar.Validar(context.Background(), e.token(t, "k1", jwt.MapClaims{"sv": 3})); err != nil {
		t.Errorf("sv vigente: %v", err)
	}
	_ = e.redis.Set("jwt:deny:usuario:u-1", "no-numero")
	if _, err := e.validar.Validar(context.Background(), e.token(t, "k1", nil)); err == nil {
		t.Error("versión ilegible debe fallar")
	}
	e.redis.Close()
	if _, err := e.validar.Validar(context.Background(), e.token(t, "k1", nil)); err == nil ||
		errors.Is(err, autenticacion.ErrTokenInvalido) {
		t.Errorf("db05 caído es una falla de infraestructura: %v", err)
	}
}

func TestJWKSCaidoOMalo(t *testing.T) {
	for nombre, h := range map[string]http.HandlerFunc{
		"500":     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"no json": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
	} {
		s := httptest.NewServer(h)
		j := autenticacion.NuevoJWKS(s.URL, s.Client())
		if _, err := j.Llave(context.Background(), "k1"); err == nil {
			t.Errorf("%s: se esperaba error", nombre)
		}
		s.Close()
	}
	j := autenticacion.NuevoJWKS("http://127.0.0.1:1", &http.Client{Timeout: time.Second})
	if _, err := j.Llave(context.Background(), "k1"); err == nil {
		t.Error("sin JWKS")
	}
	if _, err := autenticacion.NuevoJWKS("::", http.DefaultClient).Llave(context.Background(), "k"); err == nil {
		t.Error("URL inválida")
	}
}

func TestSinRevocacion(t *testing.T) {
	e := nuevoEntorno(t)
	v := autenticacion.NuevoValidador(autenticacion.NuevoJWKS(e.jwks.URL, e.jwks.Client()), emisor, nil)
	_ = e.redis.Set("jwt:deny:j-1", "1")
	if _, err := v.Validar(context.Background(), e.token(t, "k1", nil)); err != nil {
		t.Errorf("sin db05 no se revisa la revocación: %v", err)
	}
}

func TestVigenteDespuesDelHandshake(t *testing.T) {
	e := nuevoEntorno(t)
	u, err := e.validar.Validar(context.Background(), e.token(t, "k1", jwt.MapClaims{"sv": 2}))
	if err != nil {
		t.Fatal(err)
	}
	if u.JTI != "j-1" || u.Version != 2 {
		t.Fatalf("usuario: %+v", u)
	}
	if err := e.validar.Vigente(context.Background(), u); err != nil {
		t.Errorf("recién validado: %v", err)
	}
	_ = e.redis.Set("jwt:deny:usuario:u-1", "3") // cambio de estado o de roles
	if err := e.validar.Vigente(context.Background(), u); !errors.Is(err, autenticacion.ErrTokenRevocado) {
		t.Errorf("sv viejo: %v", err)
	}
	e.redis.Del("jwt:deny:usuario:u-1")
	_ = e.redis.Set("jwt:deny:j-1", "1") // logout
	if err := e.validar.Vigente(context.Background(), u); !errors.Is(err, autenticacion.ErrTokenRevocado) {
		t.Errorf("jti revocado: %v", err)
	}
}
