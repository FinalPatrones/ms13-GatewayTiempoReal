package app

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/salud"
)

// Construir arma el router y los clientes de db04 y db05. cerrar los libera.
// Por ahora solo expone /salud con el estado de las dependencias; el WebSocket
// /ws llega en la siguiente rama.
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
	// Siempre 200: el CD y el monitoreo usan /salud como prueba de vida; el
	// detalle de cada dependencia va en el cuerpo.
	r.GET("/salud", func(c *gin.Context) {
		c.JSON(http.StatusOK, salud.Revisar(c.Request.Context(), cfg.TiempoChequeo, chequeos))
	})
	return r, cerrar, nil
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
