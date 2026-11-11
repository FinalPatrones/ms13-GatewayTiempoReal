// Package autenticacion valida el access token de ms01 al abrir el WebSocket:
// firma RS256 con el JWKS de ms01 (caché por kid), emisor, vencimiento,
// revocación del token (jwt:deny:{jti}) y de las sesiones del usuario
// (jwt:deny:usuario:{sub} contra el claim sv) en db05, y estado de la cuenta.
// Es lo mismo que revisa GET /auth/verificar de ms01 para inf01.
package autenticacion

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
)

var (
	// ErrTokenInvalido: firma, emisor, vencimiento o formato inválidos.
	ErrTokenInvalido = errors.New("token inválido o vencido")
	// ErrTokenRevocado: el token o las sesiones del usuario fueron revocados.
	ErrTokenRevocado = errors.New("token revocado")
	// ErrCuentaInactiva: la cuenta está INACTIVO.
	ErrCuentaInactiva = errors.New("cuenta inactiva")
)

// Usuario autenticado en el handshake. JTI y Version (claim sv) sirven para
// volver a revisar la revocación mientras el socket sigue abierto.
type Usuario struct {
	ID      string
	Estado  string
	Expira  time.Time
	JTI     string
	Version int64
}

// Revocacion consulta db05.
type Revocacion interface {
	TokenRevocado(ctx context.Context, jti string) (bool, error)
	// VersionMinima devuelve la versión de sesión mínima vigente; false si no hay.
	VersionMinima(ctx context.Context, usuario string) (int64, bool, error)
}

// RevocacionRedis lee jwt:deny:{jti} y jwt:deny:usuario:{id} (los escribe ms01).
type RevocacionRedis struct{ Cliente redis.UniversalClient }

// TokenRevocado indica si el jti está en la lista de revocados.
func (r RevocacionRedis) TokenRevocado(ctx context.Context, jti string) (bool, error) {
	n, err := r.Cliente.Exists(ctx, "jwt:deny:"+jti).Result()
	return n > 0, err
}

// VersionMinima lee la versión de sesión mínima del usuario.
func (r RevocacionRedis) VersionMinima(ctx context.Context, usuario string) (int64, bool, error) {
	v, err := r.Cliente.Get(ctx, "jwt:deny:usuario:"+usuario).Result()
	if errors.Is(err, redis.Nil) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil, err
}

// Validador de access tokens.
type Validador struct {
	jwks       *JWKS
	emisor     string
	revocacion Revocacion // nil → sin db05 no se revisa la revocación
}

// NuevoValidador crea el validador.
func NuevoValidador(jwks *JWKS, emisor string, revocacion Revocacion) *Validador {
	return &Validador{jwks: jwks, emisor: emisor, revocacion: revocacion}
}

// Validar revisa el token y devuelve el usuario.
func (v *Validador) Validar(ctx context.Context, token string) (Usuario, error) {
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return v.jwks.Llave(ctx, kid)
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(v.emisor), jwt.WithExpirationRequired())
	if err != nil {
		return Usuario{}, fmt.Errorf("%w: %w", ErrTokenInvalido, err)
	}
	sub, _ := claims.GetSubject()
	exp, _ := claims.GetExpirationTime()
	jti, _ := claims["jti"].(string)
	estado, _ := claims["estado"].(string)
	if sub == "" || jti == "" {
		return Usuario{}, fmt.Errorf("%w: faltan sub o jti", ErrTokenInvalido)
	}
	if estado == "INACTIVO" {
		return Usuario{}, ErrCuentaInactiva
	}
	sv, _ := claims["sv"].(float64)
	usuario := Usuario{ID: sub, Estado: estado, Expira: exp.Time, JTI: jti, Version: int64(sv)}
	if err := v.Vigente(ctx, usuario); err != nil {
		return Usuario{}, err
	}
	return usuario, nil
}

// Vigente revisa en db05 que el token no se haya revocado (logout, jwt:deny:{jti})
// y que la versión de sesión siga vigente (cambio de estado o de roles,
// jwt:deny:usuario:{sub}). ms13 la llama en el handshake y luego periódicamente
// mientras el socket sigue abierto. Sin db05 no revisa nada.
func (v *Validador) Vigente(ctx context.Context, u Usuario) error {
	if v.revocacion == nil {
		return nil
	}
	revocado, err := v.revocacion.TokenRevocado(ctx, u.JTI)
	if err != nil {
		return fmt.Errorf("revisar revocación en db05: %w", err)
	}
	if revocado {
		return ErrTokenRevocado
	}
	minima, hay, err := v.revocacion.VersionMinima(ctx, u.ID)
	if err != nil {
		return fmt.Errorf("revisar versión de sesión en db05: %w", err)
	}
	if hay && u.Version < minima {
		return ErrTokenRevocado
	}
	return nil
}

// JWKS guarda las llaves públicas de ms01 por kid y recarga ante un kid
// desconocido, a lo sumo una vez por intervalo (rotación de llaves).
type JWKS struct {
	url       string
	http      *http.Client
	intervalo time.Duration

	mu       sync.Mutex
	llaves   map[string]*rsa.PublicKey
	cargadas time.Time
}

// NuevoJWKS crea la caché; no descarga nada hasta la primera validación.
func NuevoJWKS(url string, cliente *http.Client) *JWKS {
	return &JWKS{url: url, http: cliente, intervalo: 30 * time.Second, llaves: map[string]*rsa.PublicKey{}}
}

// Llave devuelve la llave del kid, recargando el JWKS si no la conoce.
func (j *JWKS) Llave(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if k, ok := j.llaves[kid]; ok {
		return k, nil
	}
	if !j.cargadas.IsZero() && time.Since(j.cargadas) < j.intervalo {
		return nil, fmt.Errorf("kid %q desconocido", kid)
	}
	if err := j.cargar(ctx); err != nil {
		return nil, err
	}
	if k, ok := j.llaves[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("kid %q desconocido", kid)
}

type documentoJWKS struct {
	Keys []struct {
		Kty string `json:"kty"`
		Kid string `json:"kid"`
		N   string `json:"n"`
		E   string `json:"e"`
	} `json:"keys"`
}

func (j *JWKS) cargar(ctx context.Context) error {
	pedido, err := http.NewRequestWithContext(ctx, http.MethodGet, j.url, nil)
	if err != nil {
		return err
	}
	respuesta, err := j.http.Do(pedido)
	if err != nil {
		return fmt.Errorf("JWKS de ms01 no responde: %w", err)
	}
	defer func() { _ = respuesta.Body.Close() }()
	if respuesta.StatusCode != http.StatusOK {
		return fmt.Errorf("JWKS de ms01 respondió %d", respuesta.StatusCode)
	}
	var doc documentoJWKS
	if err := json.NewDecoder(respuesta.Body).Decode(&doc); err != nil {
		return fmt.Errorf("JWKS ilegible: %w", err)
	}
	llaves := map[string]*rsa.PublicKey{}
	for _, k := range doc.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		exp := 0
		for _, b := range e {
			exp = exp<<8 | int(b)
		}
		llaves[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exp}
	}
	j.llaves = llaves
	j.cargadas = time.Now()
	return nil
}
