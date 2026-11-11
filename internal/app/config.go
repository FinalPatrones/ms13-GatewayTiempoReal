// Package app lee la configuración de ms13 y arma el servicio.
package app

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"
)

// JWKSPorDefecto es el JWKS de ms01 dentro de la red backend.
const JWKSPorDefecto = "http://ms01:8080/.well-known/jwks.json"

// EmisorPorDefecto es el iss de los JWT de ms01 (MS01_JWT_EMISOR en ms01).
const EmisorPorDefecto = "acciones-ud-ms01"

// Config de ms13. Ninguna variable es un secreto propio de ms13: las URL de
// db04, db05 e inf02 (con sus claves) llegan en ms13.datos.env, que escribe el
// rol bases_datos de inf05, y el JWKS de ms01 es público. Por eso ms13 no tiene
// carpeta en Infisical.
type Config struct {
	Puerto string
	// RedisCacheURL es db04 (redis-cache): canales ticks.{ticker} y usuario.{id}.
	RedisCacheURL string
	// RedisStateURL es db05 (redis-state): lectura de jwt:deny:*.
	RedisStateURL string
	// RabbitURL es inf02, vhost /soporte (cola ms13.eventos).
	RabbitURL string
	// JWKSURL son las llaves públicas de ms01 para validar el JWT en el handshake.
	JWKSURL string
	// JWTEmisor es el iss esperado en el JWT.
	JWTEmisor string
	// TiempoChequeo acota cada chequeo de /salud.
	TiempoChequeo time.Duration
	// Origenes permitidos en /ws además del mismo host (WS_ORIGENES, p. ej. localhost:4200).
	Origenes []string
	// RevisionRevocacion: cada cuánto se revisa en db05 si el token de un socket
	// abierto se revocó (WS_REVISION_REVOCACION).
	RevisionRevocacion time.Duration
}

// ConfigDesdeEntorno lee las variables con sus valores por defecto y valida
// el formato de las URL (sin conectarse).
func ConfigDesdeEntorno(getenv func(string) string) (Config, error) {
	valor := func(clave, porDefecto string) string {
		if v := strings.TrimSpace(getenv(clave)); v != "" {
			return v
		}
		return porDefecto
	}
	cfg := Config{
		Puerto:        valor("PUERTO", "8080"),
		RedisCacheURL: valor("REDIS_CACHE_URL", ""),
		RedisStateURL: valor("REDIS_STATE_URL", ""),
		RabbitURL:     valor("RABBITMQ_URL_SOPORTE", ""),
		JWKSURL:       valor("MS01_JWKS_URL", JWKSPorDefecto),
		JWTEmisor:     valor("MS01_JWT_EMISOR", EmisorPorDefecto),
		TiempoChequeo: 2 * time.Second,

		RevisionRevocacion: 10 * time.Second,
	}
	for _, o := range strings.Split(valor("WS_ORIGENES", ""), ",") {
		if o = strings.TrimSpace(o); o != "" {
			cfg.Origenes = append(cfg.Origenes, o)
		}
	}
	if v := valor("SALUD_TIEMPO_CHEQUEO", ""); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return cfg, fmt.Errorf("SALUD_TIEMPO_CHEQUEO: duración inválida %q (use p. ej. 2s)", v)
		}
		cfg.TiempoChequeo = d
	}
	if v := valor("WS_REVISION_REVOCACION", ""); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return cfg, fmt.Errorf("WS_REVISION_REVOCACION: duración inválida %q (use p. ej. 10s)", v)
		}
		cfg.RevisionRevocacion = d
	}
	for clave, u := range map[string]string{"REDIS_CACHE_URL": cfg.RedisCacheURL, "REDIS_STATE_URL": cfg.RedisStateURL} {
		if u == "" {
			continue
		}
		if _, err := redis.ParseURL(u); err != nil {
			// No se incluye la URL en el error: lleva la clave de Redis.
			return cfg, fmt.Errorf("%s no es una URL de Redis válida", clave)
		}
	}
	if cfg.RabbitURL != "" {
		if _, err := amqp.ParseURI(cfg.RabbitURL); err != nil {
			return cfg, fmt.Errorf("RABBITMQ_URL_SOPORTE no es una URL AMQP válida")
		}
	}
	if u, err := url.Parse(cfg.JWKSURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return cfg, fmt.Errorf("MS01_JWKS_URL: %q no es una URL http(s)", cfg.JWKSURL)
	}
	return cfg, nil
}
