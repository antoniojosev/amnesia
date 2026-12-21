package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Una sesión suelta recibe su hilo con la carpeta donde se trabaja; la segunda en
// la misma carpeta recibe el suyo y la propuesta de unirse al primero; unirla lo
// deja en un solo hilo.
func TestNuevaSesionSueltaCreaHiloYLaSegundaProponeUnirse(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	r1, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, e.repo)
	limpiarLanzamiento(e.repo)
	if r1.Sesion.Hilo == "" || r1.Agente.Hilo != r1.Sesion.Hilo {
		t.Fatalf("la sesión suelta debe tener hilo, también en el registro vivo: %+v", r1)
	}
	hs, err := e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, "")
	if err != nil || len(hs) != 1 {
		t.Fatalf("hilos abiertos: %+v %v", hs, err)
	}
	h1 := hs[0]
	if h1.ID != r1.Sesion.Hilo || h1.Carpeta != e.repo || !h1.Auto || h1.Sesiones != 1 || h1.Vivas != 1 || h1.UltimoAgente != domain.HerramientaClaude || h1.Propuesta != nil || h1.Sesion != r1.Sesion.ID {
		t.Fatalf("hilo: %+v", h1)
	}

	r2, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Sesion.Hilo == "" || r2.Sesion.Hilo == h1.ID {
		t.Fatalf("la segunda tiene su propio hilo: %+v", r2.Sesion)
	}
	hs, _ = e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, "")
	if len(hs) != 2 {
		t.Fatalf("hilos abiertos: %+v", hs)
	}
	var h2 HiloVista
	for _, h := range hs {
		if h.ID == r2.Sesion.Hilo {
			h2 = h
		}
	}
	if h2.Propuesta == nil || h2.Propuesta.Hilo.ID != h1.ID || h2.Propuesta.Sesion != r2.Sesion.ID || !h2.Propuesta.MismaCarpeta {
		t.Fatalf("la segunda debe proponer unirse al primero: %+v", h2.Propuesta)
	}
	sug, err := e.tr.SugerenciaDeHilo(e.ctx, "personal", r2.Sesion.ID)
	if err != nil || len(sug.Candidatas) != 1 || sug.Candidatas[0].Hilo.ID != h1.ID {
		t.Fatalf("sugerencia por la API: %+v %v", sug, err)
	}

	// «Unir a…»: la sesión pasa al primer hilo y el que se creó solo desaparece.
	se, h, err := e.tr.AsignarHilo(e.ctx, "personal", r2.Sesion.ID, h1.ID)
	if err != nil || se.Hilo != h1.ID || h.ID != h1.ID {
		t.Fatalf("unir: %+v %+v %v", se, h, err)
	}
	if s, _ := e.tr.Sesiones.Obtener(r2.Sesion.ID); s.Hilo != h1.ID {
		t.Errorf("el registro vivo debe llevar el hilo nuevo: %+v", s)
	}
	hs, _ = e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, "")
	if len(hs) != 1 || hs[0].ID != h1.ID || hs[0].Sesiones != 2 || hs[0].Propuesta != nil {
		t.Fatalf("tras unir: %+v", hs)
	}
}

// Una sesión con tarjeta o con hilo pedido no recibe hilo propio.
func TestNuevaSesionConTarjetaOHiloNoCreaHiloPropio(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "algo"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Tarjeta: tj.ID, Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	if r.Sesion.Hilo != "" {
		t.Fatalf("con tarjeta no hay hilo propio: %+v", r.Sesion)
	}
	h, err := e.tr.CrearHilo(e.ctx, PeticionHilo{Workspace: "personal", Nombre: "Checkout"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Hilo: h.ID})
	if err != nil || r2.Sesion.Hilo != h.ID {
		t.Fatalf("con hilo pedido se queda en él: %+v %v", r2.Sesion, err)
	}
	if hs, _ := e.tr.ListarHilos(e.ctx, "personal", "", ""); len(hs) != 1 {
		t.Fatalf("no se crearon hilos de más: %+v", hs)
	}
}

// 14 días sin actividad archivan el hilo; retomar la sesión lo devuelve a la vista.
func TestHiloSeArchivaALos14DiasYVuelveAlRetomar(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	ahora := time.Now()
	e.tr.Reloj = func() time.Time { return ahora }
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	id, hilo := res.Sesion.ID, res.Sesion.Hilo
	leerLanzamiento(t, e.repo)
	limpiarLanzamiento(e.repo)

	// La conversación existe (para poder retomarla) y la terminal se cierra.
	transcripto := filepath.Join(e.ws.Identidad.ClaudeConfigDir, "projects", "-x", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcripto), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcripto, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.tr.CerrarTerminal(res.Terminal, true); err != nil {
		t.Fatal(err)
	}
	mem, _ := e.tr.Memoria.De("personal")
	for limite := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if se, _ := mem.Sesion(e.ctx, id); !se.Fin.IsZero() {
			break
		}
		if time.Now().After(limite) {
			t.Fatal("la memoria no anotó el fin de la sesión")
		}
	}

	// Con la sesión recién terminada no hay nada que archivar.
	if n := e.tr.ArchivarHilos(e.ctx); n != 0 {
		t.Fatalf("recién terminada: %d archivados", n)
	}
	ahora = ahora.AddDate(0, 0, 15)
	if n := e.tr.ArchivarHilos(e.ctx); n != 1 {
		t.Fatalf("a los 15 días debe archivar 1, archivó %d", n)
	}
	if hs, _ := e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, ""); len(hs) != 0 {
		t.Fatalf("el archivado no figura entre los abiertos: %+v", hs)
	}
	arch, _ := e.tr.ListarHilos(e.ctx, "personal", "archivado", "")
	if len(arch) != 1 || arch[0].ID != hilo || !arch[0].EstaArchivado() {
		t.Fatalf("archivados: %+v", arch)
	}

	// Retomar la sesión lo devuelve a la vista.
	if r, err := e.tr.Retomar(e.ctx, id, "", olga); err != nil || !r.Retomada {
		t.Fatalf("retomar: %+v %v", r, err)
	}
	leerLanzamiento(t, e.repo)
	hs, _ := e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, "")
	if len(hs) != 1 || hs[0].ID != hilo || hs[0].EstaArchivado() || hs[0].Vivas != 1 {
		t.Fatalf("tras retomar: %+v", hs)
	}
	if s, _ := e.tr.Sesiones.Obtener(id); s.Estado == agente.Terminada && s.Hilo != hilo {
		t.Errorf("registro: %+v", s)
	}
}

// Una sesión suelta anterior a los hilos recibe el suyo al retomarla.
func TestRetomarUnaSesionSueltaSinHiloLeDaHilo(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	mem, _ := e.tr.Memoria.De("personal")
	ahora := time.Now()
	id := "5e1b0010-0000-4000-8000-000000000010"
	se := domain.Sesion{
		ID: id, Workspace: "personal", Host: "h", Repo: "catalogo", Dir: e.repo, Herramienta: domain.HerramientaClaude,
		Origen: domain.OrigenAmnesia, Terminal: IDTerminalSesion(id), Inicio: ahora.Add(-48 * time.Hour), Fin: ahora.Add(-47 * time.Hour), Resultado: "terminada",
	}
	if err := mem.GuardarSesion(e.ctx, se); err != nil {
		t.Fatal(err)
	}
	transcripto := filepath.Join(e.ws.Identidad.ClaudeConfigDir, "projects", "-x", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcripto), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcripto, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := e.tr.Retomar(e.ctx, id, "", olga)
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, e.repo)
	if r.Sesion.Hilo == "" {
		t.Fatalf("la sesión retomada debe recibir su hilo: %+v", r.Sesion)
	}
	if s, _ := e.tr.Sesiones.Obtener(id); s.Hilo != r.Sesion.Hilo {
		t.Errorf("registro vivo: %+v", s)
	}
	hs, _ := e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, "")
	if len(hs) != 1 || hs[0].ID != r.Sesion.Hilo || hs[0].Carpeta != e.repo || hs[0].Vivas != 1 {
		t.Fatalf("hilos: %+v", hs)
	}
}

// La lista de hilos (que la interfaz repite cada pocos segundos) solo muestra la
// propuesta ya guardada: no recalcula con la búsqueda de texto los candidatos de
// cada hilo creado solo. Quien quiera el cálculo al momento lo pide a
// SugerenciaDeHilo.
func TestListarHilosUsaSoloLaPropuestaGuardada(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	r1, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := e.tr.memoriaDe("personal")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.RegistrarTurno(e.ctx, "personal", r1.Sesion.ID, "arreglemos el checkout: el botón de pagar no responde"); err != nil {
		t.Fatal(err)
	}
	// El hilo que se parece nace después del primer mensaje: no hay propuesta guardada.
	checkout, err := e.tr.CrearHilo(e.ctx, PeticionHilo{Workspace: "personal", Nombre: "Checkout"})
	if err != nil {
		t.Fatal(err)
	}
	sug, err := e.tr.SugerenciaDeHilo(e.ctx, "personal", r1.Sesion.ID)
	if err != nil || len(sug.Candidatas) == 0 || sug.Candidatas[0].Hilo.ID != checkout.ID {
		t.Fatalf("a pedido sí se calcula: %+v %v", sug, err)
	}
	hs, err := e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hs {
		if h.ID == r1.Sesion.Hilo && h.Propuesta != nil {
			t.Fatalf("la lista no debe calcular candidatos: %+v", h.Propuesta)
		}
	}
}
