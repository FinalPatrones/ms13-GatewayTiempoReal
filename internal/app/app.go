package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/autenticacion"
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/salud"
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/tiemporeal"
)

// Construir arma el router y los clientes de db04 y db05. cerrar los libera.
// Expone /salud con el estado de las dependencias y el WebSocket /ws, que
// reenvía a cada usuario lo que se publica en usuario.{id} de db04.
func Construir(cfg Config, log *slog.Logger, marcar salud.Marcador) (handler http.Handler, cerrar func(), err error) {
	cache, err := clienteRedis(cfg.RedisCacheURL)
	if err != nil {
		return nil, nil, fmt.Errorf("REDIS_CACHE_URL: %w", err)
	}
	estado, err := clienteRedis(cfg.RedisStateURL)
	if err != nil {
		cerrarRedis(cache)
		return nil, nil, fmt.Errorf("REDIS_STATE_URL: %w", err)
	}
	cerrar = func() {
		cerrarRedis(cache)
		cerrarRedis(estado)
	}
	for nombre, falta := range map[string]bool{
		"REDIS_CACHE_URL (db04)": cfg.RedisCacheURL == "", "REDIS_STATE_URL (db05)": cfg.RedisStateURL == "",
		"RABBITMQ_URL_SOPORTE (inf02)": cfg.RabbitURL == "",
	} {
		if falta {
			log.Warn("variable sin configurar; en la VPS llega en ms13.datos.env (inf05, rol bases_datos)", "variable", nombre)
		}
	}

	chequeos := []salud.Chequeo{
		salud.Redis("db04", cache),
		salud.Redis("db05", estado),
		salud.RabbitMQ("inf02", cfg.RabbitURL, marcar),
		salud.JWKS("ms01-jwks", cfg.JWKSURL, &http.Client{Timeout: cfg.TiempoChequeo}),
	}

	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	r.GET("/ws", manejadorWS(cfg, cache, estado, log, &cerrar))
	// Siempre 200: el CD y el monitoreo usan /salud como prueba de vida; el
	// detalle de cada dependencia va en el cuerpo.
	r.GET("/salud", func(c *gin.Context) {
		c.JSON(http.StatusOK, salud.Revisar(c.Request.Context(), cfg.TiempoChequeo, chequeos))
	})
	return r, cerrar, nil
}

// manejadorWS arma /ws. Sin db04 no hay de dónde leer los mensajes: responde 503.
func manejadorWS(cfg Config, cache, estado *redis.Client, log *slog.Logger, cerrar *func()) gin.HandlerFunc {
	if cache == nil {
		return func(c *gin.Context) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "no_disponible", "mensaje": "falta REDIS_CACHE_URL (db04)"})
		}
	}
	var revocacion autenticacion.Revocacion
	if estado != nil {
		revocacion = autenticacion.RevocacionRedis{Cliente: estado}
	} else {
		log.Warn("sin REDIS_STATE_URL (db05) no se revisa la revocación de los tokens en /ws")
	}
	validador := autenticacion.NuevoValidador(
		autenticacion.NuevoJWKS(cfg.JWKSURL, &http.Client{Timeout: 5 * time.Second}), cfg.JWTEmisor, revocacion)
	ctx, parar := context.WithCancel(context.Background())
	sub := tiemporeal.NuevoSuscriptorRedis(ctx, cache)
	hub := tiemporeal.NuevoHub(sub, log)
	go hub.Ejecutar(ctx)
	anterior := *cerrar
	*cerrar = func() {
		parar()
		_ = sub.Cerrar()
		anterior()
	}
	return tiemporeal.Manejador(validador, hub, tiemporeal.Config{Origenes: cfg.Origenes}, log)
}

// clienteRedis devuelve nil si la URL está vacía (dependencia sin configurar).
func clienteRedis(url string) (*redis.Client, error) {
	if url == "" {
		return nil, nil
	}
	opciones, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("URL de Redis inválida")
	}
	return redis.NewClient(opciones), nil
}

func cerrarRedis(c *redis.Client) {
	if c != nil {
		_ = c.Close()
	}
}
