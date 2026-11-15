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
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/eventos"
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/salud"
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/tiemporeal"
)

// Construir arma el router y los clientes de db04 y db05. cerrar los libera.
// Expone /salud con el estado de las dependencias y el WebSocket /ws, que
// reenvía a cada usuario lo que se publica en usuario.{id} de db04. Con inf02
// y db04 configurados también consume ms13.eventos (órdenes, saldo, alertas y
// cambios de estado de la cuenta) y lo publica en usuario.{id}.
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

	iniciarConsumidor(cfg, cache, log, &cerrar)

	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	ws, hub := manejadorWS(cfg, cache, estado, log, &cerrar)
	r.GET("/ws", ws)
	r.GET("/admin/conexiones", manejadorConexiones(hub, cfg.TiempoChequeo, chequeos))
	// Siempre 200: el CD y el monitoreo usan /salud como prueba de vida; el
	// detalle de cada dependencia va en el cuerpo.
	r.GET("/salud", func(c *gin.Context) {
		c.JSON(http.StatusOK, salud.Revisar(c.Request.Context(), cfg.TiempoChequeo, chequeos))
	})
	return r, cerrar, nil
}

// manejadorWS arma /ws y devuelve el hub (nil sin db04). Sin db04 no hay de dónde
// leer los mensajes: responde 503.
func manejadorWS(cfg Config, cache, estado *redis.Client, log *slog.Logger, cerrar *func()) (gin.HandlerFunc, *tiemporeal.Hub) {
	if cache == nil {
		return func(c *gin.Context) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "no_disponible", "mensaje": "falta REDIS_CACHE_URL (db04)"})
		}, nil
	}
	var revocacion autenticacion.Revocacion
	if estado != nil {
		revocacion = autenticacion.RevocacionRedis{Cliente: estado}
	} else {
		log.Warn("sin REDIS_STATE_URL (db05) no se revisa la revocación de los tokens en /ws")
	}
	validador := autenticacion.NuevoValidador(
		autenticacion.NuevoJWKS(cfg.JWKSURL, &http.Client{Timeout: 5 * time.Second}), cfg.JWTEmisor, revocacion)
	sub := tiemporeal.NuevoSuscriptorRedis(context.Background(), cache)
	hub := tiemporeal.NuevoHub(sub, log)
	go hub.Ejecutar()
	anterior := *cerrar
	*cerrar = func() {
		hub.Detener()
		_ = sub.Cerrar()
		anterior()
	}
	return tiemporeal.Manejador(validador, hub,
		tiemporeal.Config{Origenes: cfg.Origenes, Revision: cfg.RevisionRevocacion}, log), hub
}

// iniciarConsumidor arranca el consumidor de ms13.eventos si hay inf02 y db04.
func iniciarConsumidor(cfg Config, cache *redis.Client, log *slog.Logger, cerrar *func()) {
	if cfg.RabbitURL == "" || cache == nil {
		log.Warn("sin RABBITMQ_URL_SOPORTE o REDIS_CACHE_URL: ms13 no entrega órdenes, saldo ni alertas")
		return
	}
	consumidor := eventos.NuevoConsumidor(eventos.Config{URL: cfg.RabbitURL}, eventos.PublicadorRedis{Cliente: cache}, log)
	go consumidor.Ejecutar()
	anterior := *cerrar
	*cerrar = func() {
		consumidor.Detener()
		anterior()
	}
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
