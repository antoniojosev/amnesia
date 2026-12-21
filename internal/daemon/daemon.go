// Package daemon implementa el proceso residente de amnesia.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/version"
)

// ErrYaHayDaemon se devuelve si otro daemon tiene el lock del host.
var ErrYaHayDaemon = errors.New("ya hay un daemon de amnesia en este host")

// Registrador permite a otras piezas añadir rutas al mux.
type Registrador func(*http.ServeMux)

// Opciones de Ejecutar.
type Opciones struct {
	Debug         bool // además de fichero, log de texto a stderr
	Registradores []Registrador
	// Proxy, si no es nil, enruta hacia las apps de los entornos por host
	// (<slug>.localhost) y por prefijo (/e/<slug>/), detrás de proteger.
	Proxy Enrutador
	// Listo, si no es nil, recibe la dirección real de escucha al arrancar.
	Listo func(addr string)
	// Acceso, si no es nil, envuelve el mux con la autenticación (internal/acceso).
	// Va por dentro de proteger: el proxy de los entornos no la pide.
	Acceso func(http.Handler) http.Handler
}

// Ejecutar arranca el daemon y bloquea hasta que ctx se cancela o falla.
func Ejecutar(ctx context.Context, cfg config.Config, rutas config.RutasAmnesia, opts Opciones) error {
	for _, d := range []string{rutas.Home, rutas.Logs, rutas.Run} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("creando %s: %w", d, err)
		}
	}
	lock, err := tomarLock(filepath.Join(rutas.Run, "amnesia.lock"))
	if err != nil {
		return err
	}
	defer lock.Close() // cerrar el fd libera el flock

	pidPath := filepath.Join(rutas.Run, "amnesia.pid")
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		return fmt.Errorf("escribiendo pid: %w", err)
	}
	defer os.Remove(pidPath)

	logf, err := os.OpenFile(filepath.Join(rutas.Logs, "amnesia.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("abriendo log: %w", err)
	}
	defer logf.Close()
	log := nuevoLogger(cfg, logf, opts.Debug)

	inicio := time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "host": cfg.Host, "version": version.Version, "inicio": inicio.UTC().Format(time.RFC3339),
		})
	})
	for _, r := range opts.Registradores {
		r(mux)
	}

	ln, err := net.Listen("tcp", cfg.Escuchar)
	if err != nil {
		return fmt.Errorf("escuchando en %s: %w", cfg.Escuchar, err)
	}
	var api http.Handler = mux
	if opts.Acceso != nil {
		api = opts.Acceso(mux)
	}
	srv := &http.Server{
		Handler:           protegerCon(api, cfg.HostsPermitidos, opts.Proxy),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	log.Info("daemon arrancado", "addr", ln.Addr().String(), "host", cfg.Host, "version", version.Version, "pid", os.Getpid())
	if opts.Listo != nil {
		opts.Listo(ln.Addr().String())
	}

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("servidor HTTP: %w", err)
		}
		return nil
	case <-ctx.Done():
	}
	log.Info("apagando daemon")
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
		log.Warn("apagado forzado", "err", err.Error())
	}
	log.Info("daemon detenido")
	return nil
}

func nuevoLogger(cfg config.Config, f *os.File, debug bool) *slog.Logger {
	var nivel slog.Level
	if err := nivel.UnmarshalText([]byte(strings.ToLower(cfg.Log.Nivel))); err != nil {
		nivel = slog.LevelInfo
	}
	if debug {
		nivel = slog.LevelDebug
	}
	h := slog.Handler(slog.NewJSONHandler(f, &slog.HandlerOptions{Level: nivel}))
	if debug {
		h = multi{h, slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: nivel})}
	}
	return slog.New(h)
}

// multi duplica registros hacia varios handlers.
type multi []slog.Handler

func (m multi) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range m {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}
func (m multi) Handle(ctx context.Context, r slog.Record) error {
	for _, h := range m {
		if h.Enabled(ctx, r.Level) {
			_ = h.Handle(ctx, r.Clone())
		}
	}
	return nil
}
func (m multi) WithAttrs(a []slog.Attr) slog.Handler {
	n := make(multi, len(m))
	for i, h := range m {
		n[i] = h.WithAttrs(a)
	}
	return n
}
func (m multi) WithGroup(g string) slog.Handler {
	n := make(multi, len(m))
	for i, h := range m {
		n[i] = h.WithGroup(g)
	}
	return n
}
