package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/app"
	"github.com/FinalPatrones/ms13-GatewayTiempoReal/internal/salud"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(log)
	ctx, parar := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer parar()
	if err := ejecutar(ctx, log, os.Getenv); err != nil {
		log.Error("ms13 detenido", "error", err)
		parar()
		os.Exit(1) //nolint:gocritic // parar ya se llamó
	}
}

// ejecutar sirve hasta que se cancele ctx (SIGINT o SIGTERM) y apaga en orden.
func ejecutar(ctx context.Context, log *slog.Logger, getenv func(string) string) error {
	cfg, err := app.ConfigDesdeEntorno(getenv)
	if err != nil {
		return fmt.Errorf("configuración inválida: %w", err)
	}
	handler, cerrar, err := app.Construir(cfg, log, salud.MarcadorAMQP)
	if err != nil {
		return err
	}
	defer cerrar()

	srv := &http.Server{Addr: ":" + cfg.Puerto, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	errServidor := make(chan error, 1)
	go func() { errServidor <- srv.ListenAndServe() }()
	log.Info("ms13 escuchando", "puerto", cfg.Puerto, "jwks", cfg.JWKSURL)

	select {
	case err := <-errServidor:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}
	log.Info("ms13 apagándose")
	apagar, cancelar := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelar()
	return srv.Shutdown(apagar)
}
