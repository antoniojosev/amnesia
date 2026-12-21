package integraciones

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/pm/client"
)

func servicioConContador(n *atomic.Int32, pmVivo bool) *Servicio {
	d := detectorSinNada("")
	d.PM = func(context.Context, string) (client.VersionInfo, error) {
		n.Add(1)
		if !pmVivo {
			return client.VersionInfo{}, errors.New("connection refused")
		}
		return client.VersionInfo{Version: "0.2.0", API: client.APIVersion}, nil
	}
	return &Servicio{Detector: d}
}

func TestDeteccionCacheadaYRefrescable(t *testing.T) {
	var n atomic.Int32
	s := servicioConContador(&n, true)
	for range 3 {
		s.Detectar(context.Background(), false)
	}
	if n.Load() != 1 {
		t.Fatalf("la detección vigente no debe repetirse, sondeos = %d", n.Load())
	}
	s.MinEntreSondeos = time.Nanosecond
	time.Sleep(time.Millisecond)
	s.Detectar(context.Background(), true)
	if n.Load() != 2 {
		t.Fatalf("refrescar fuerza un sondeo, sondeos = %d", n.Load())
	}
	s.TTL = time.Nanosecond
	time.Sleep(time.Millisecond)
	s.Detectar(context.Background(), false)
	if n.Load() != 3 {
		t.Fatalf("una detección caducada se repite, sondeos = %d", n.Load())
	}
}

// ?refrescar=1 no es un martillo: un GET local no puede relanzar los sondeos
// (que lanzan procesos de systemd) sin un mínimo entre uno y otro.
func TestRefrescarRespetaElMinimoEntreSondeos(t *testing.T) {
	var n atomic.Int32
	s := servicioConContador(&n, true)
	for range 5 {
		s.Detectar(context.Background(), true)
	}
	if n.Load() != 1 {
		t.Fatalf("refrescar seguido debe usar el sondeo reciente, sondeos = %d", n.Load())
	}
	s.MinEntreSondeos = time.Nanosecond
	time.Sleep(time.Millisecond)
	s.Detectar(context.Background(), true)
	if n.Load() != 2 {
		t.Fatalf("pasado el mínimo, refrescar vuelve a sondear, sondeos = %d", n.Load())
	}
}

func TestLlamadasSimultaneasComparteSondeo(t *testing.T) {
	var n atomic.Int32
	s := servicioConContador(&n, true)
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() { defer wg.Done(); s.Detectar(context.Background(), false) }()
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("sondeos = %d", n.Load())
	}
}

// Que quien preguntó cancele no debe dejar en caché una detección a medias.
func TestContextoCanceladoNoEnvenenaLaCache(t *testing.T) {
	var n atomic.Int32
	s := servicioConContador(&n, true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if d := s.Detectar(ctx, false); !d.PM.Disponible {
		t.Fatalf("la detección no depende del contexto de quien pregunta: %+v", d.PM)
	}
}

func TestConfigPorWorkspaceSobreElDaemon(t *testing.T) {
	s := &Servicio{
		Daemon: Config{Procesos: "propio", Errores: Origen{Proveedor: "trapline"}},
		Workspace: func(n string) (Config, bool) {
			if n == "nimbo" {
				return Config{Procesos: "pm", Secretos: Secretos{Cargar: Origen{Comando: Comando{"doppler"}}}}, true
			}
			return Config{}, n == "vacio"
		},
	}
	c, err := s.Config("")
	if err != nil || c.Procesos != "propio" {
		t.Fatalf("daemon: %+v %v", c, err)
	}
	c, err = s.Config("nimbo")
	if err != nil || c.Procesos != "pm" || c.Errores.Proveedor != "trapline" || c.Secretos.Cargar.Comando[0] != "doppler" {
		t.Fatalf("nimbo: %+v %v", c, err)
	}
	c, err = s.Config("vacio")
	if err != nil || c.Procesos != "propio" {
		t.Fatalf("un workspace sin sección hereda la del daemon: %+v %v", c, err)
	}
	if _, err := s.Config("no-existe"); !errors.Is(err, ErrWorkspaceDesconocido) {
		t.Fatalf("%v", err)
	}
	if _, err := (&Servicio{}).Config("x"); !errors.Is(err, ErrWorkspaceDesconocido) {
		t.Fatalf("sin workspaces cargados: %v", err)
	}
}

func TestRespuestaConPMApagado(t *testing.T) {
	var n atomic.Int32
	s := servicioConContador(&n, false)
	s.Daemon = Config{Procesos: "pm"}
	r, err := s.Respuesta(context.Background(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Integraciones.PM.Disponible || r.Procesos.Pedido != "pm" || r.Procesos.Efectivo != "propio" || r.Procesos.Motivo == "" {
		t.Fatalf("%+v", r)
	}
	if r.Config.Procesos != "pm" {
		t.Fatalf("%+v", r.Config)
	}
}

func TestEstadoPMSeCacheaYNoLanzaLaDeteccionCompleta(t *testing.T) {
	var n atomic.Int32
	s := servicioConContador(&n, true)
	for range 3 {
		if est := s.EstadoPM(context.Background()); !est.Disponible {
			t.Fatalf("pm debía estar disponible: %+v", est)
		}
	}
	if n.Load() != 1 {
		t.Fatalf("el estado vigente de pm no debe repetirse, sondeos = %d", n.Load())
	}
	s.TTL = time.Nanosecond
	time.Sleep(time.Millisecond)
	s.EstadoPM(context.Background())
	if n.Load() != 2 {
		t.Fatalf("un estado caducado se repite, sondeos = %d", n.Load())
	}

	var m atomic.Int32
	apagado := servicioConContador(&m, false)
	if est := apagado.EstadoPM(context.Background()); est.Disponible || est.Motivo == "" {
		t.Fatalf("con pm apagado el estado lo dice: %+v", est)
	}
}

// Un binario configurado por ruta cuenta como detectado aunque no esté en el PATH.
func TestRutaConfiguradaCuentaComoDetectado(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "trapline")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plano := filepath.Join(t.TempDir(), "no-ejecutable")
	if err := os.WriteFile(plano, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cuando := func(ruta string) Respuesta {
		var n atomic.Int32
		s := servicioConContador(&n, false)
		s.Daemon = Config{Errores: Origen{Proveedor: PresetTrapline, Ruta: ruta}}
		r, err := s.Respuesta(context.Background(), "", false)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := cuando(bin); !r.Integraciones.Trapline.Disponible {
		t.Errorf("la ruta configurada es un ejecutable: %+v", r.Integraciones.Trapline)
	}
	for _, ruta := range []string{plano, filepath.Join(t.TempDir(), "no-existe")} {
		if r := cuando(ruta); r.Integraciones.Trapline.Disponible || r.Integraciones.Trapline.Motivo == "" {
			t.Errorf("%q no es un programa: %+v", ruta, r.Integraciones.Trapline)
		}
	}
	if r := cuando(""); r.Integraciones.Trapline.Disponible {
		t.Error("sin ruta se mira solo el PATH, que en la prueba no tiene trapline")
	}
}

// Lo mismo para kip: su ruta configurada (en compartir o en traer) cuenta como detectado.
func TestRutaDeKipConfiguradaCuentaComoDetectada(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kip")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plano := filepath.Join(t.TempDir(), "no-ejecutable")
	if err := os.WriteFile(plano, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cuando := func(c Secretos) Respuesta {
		var n atomic.Int32
		s := servicioConContador(&n, false)
		s.Daemon = Config{Secretos: c}
		r, err := s.Respuesta(context.Background(), "", false)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, c := range []Secretos{
		{Compartir: Origen{Proveedor: PresetKip, Ruta: bin}},
		{Traer: Origen{Proveedor: PresetKip, Ruta: bin}},
	} {
		if r := cuando(c); !r.Integraciones.Kip.Disponible {
			t.Errorf("la ruta configurada es un ejecutable: %+v", r.Integraciones.Kip)
		}
	}
	for _, ruta := range []string{plano, filepath.Join(t.TempDir(), "no-existe")} {
		if r := cuando(Secretos{Compartir: Origen{Proveedor: PresetKip, Ruta: ruta}}); r.Integraciones.Kip.Disponible || r.Integraciones.Kip.Motivo == "" {
			t.Errorf("%q no es un programa: %+v", ruta, r.Integraciones.Kip)
		}
	}
	if r := cuando(Secretos{Compartir: Origen{Proveedor: PresetKip}}); r.Integraciones.Kip.Disponible {
		t.Error("sin ruta se mira solo el PATH, que en la prueba no tiene kip")
	}
	// Compartir y traer con rutas distintas: kip está disponible si alguna sirve,
	// sin que importe cuál de las dos sea.
	for nombre, c := range map[string]Secretos{
		"compartir sirve y traer no": {Compartir: Origen{Proveedor: PresetKip, Ruta: bin}, Traer: Origen{Proveedor: PresetKip, Ruta: plano}},
		"traer sirve y compartir no": {Compartir: Origen{Proveedor: PresetKip, Ruta: plano}, Traer: Origen{Proveedor: PresetKip, Ruta: bin}},
	} {
		if r := cuando(c); !r.Integraciones.Kip.Disponible {
			t.Errorf("%s: kip debe verse disponible: %+v", nombre, r.Integraciones.Kip)
		}
	}
	if r := cuando(Secretos{Compartir: Origen{Proveedor: PresetKip, Ruta: plano}, Traer: Origen{Proveedor: PresetKip, Ruta: plano}}); r.Integraciones.Kip.Disponible || r.Integraciones.Kip.Motivo == "" {
		t.Errorf("si ninguna sirve, no está disponible y dice por qué: %+v", r.Integraciones.Kip)
	}
}
