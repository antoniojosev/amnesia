package app

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/diffstat"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// preparadorGit crea de verdad la rama y el worktree (con git), sin puertos ni
// bootstrap: lo justo para ver que el hilo pasa a trabajar ahí.
type preparadorGit struct {
	ids []string // los «id de tarjeta» con que se pidió (la clave del hilo)
}

func (p *preparadorGit) Preparar(ctx context.Context, ws workspace.Workspace, id, titulo, repo, base, rama, tipo, slug string) (workspace.Resultado, error) {
	p.ids = append(p.ids, id)
	s := workspace.Slug(id, titulo)
	res := workspace.Resultado{Rama: "hilo/" + s, Base: "main", Worktree: filepath.Join(ws.Raiz, repo, ".claude", "worktrees", s)}
	if out, err := exec.CommandContext(ctx, "git", "-C", filepath.Join(ws.Raiz, repo), "worktree", "add", "-q", "-b", res.Rama, res.Worktree, "main").CombinedOutput(); err != nil {
		return res, errors.New(string(out))
	}
	return res, nil
}

func (p *preparadorGit) Retomar(ctx context.Context, ws workspace.Workspace, id, repo, wt string) (workspace.Resultado, error) {
	return workspace.Resultado{Worktree: wt}, nil
}

func TestAbrirHiloConClaudeYMensaje(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	e.tr.DiffDe = func(carpeta, base string) (diffstat.Stat, bool) {
		if carpeta != e.repo || base != "main" {
			t.Errorf("diff pedido de %s contra %q", carpeta, base)
		}
		return diffstat.Stat{Anadidas: 3, Quitadas: 1}, true
	}
	res, err := e.tr.AbrirHilo(e.ctx, PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Agente: "claude", Mensaje: "Arreglar el checkout\ncon detalle"})
	if err != nil {
		t.Fatal(err)
	}
	h := res.Hilo
	if h.Numero != 1 || h.Clave != "LS-H01" || h.Repo != "catalogo" || h.Rama != "main" || h.Nombre != "Arreglar el checkout" {
		t.Fatalf("hilo: %+v", h)
	}
	if h.Diff == nil || h.Diff.Anadidas != 3 || h.Estado != domain.HiloAbierto || h.Actualizado.IsZero() {
		t.Fatalf("diff, estado o actividad: %+v", h)
	}
	if res.Terminal == "" || res.Sesion == "" {
		t.Fatalf("sin terminal o sesión: %+v", res)
	}
	args, env := leerLanzamiento(t, e.repo)
	if len(args) < 2 || args[len(args)-2] != "--" || args[len(args)-1] != "Arreglar el checkout" {
		// el claude falso parte los argumentos por líneas: el mensaje llega entero
		// como un argumento, y su primera línea es la última que se ve aquí
		if !strings.Contains(strings.Join(args, "\n"), "--\nArreglar el checkout\ncon detalle") {
			t.Fatalf("el mensaje no va tras «--»: %q", args)
		}
	}
	if env["cwd"] != e.repo {
		t.Fatalf("cwd: %v", env)
	}
	mem, _ := e.tr.Memoria.De("personal")
	se, err := mem.Sesion(e.ctx, res.Sesion)
	if err != nil || se.Hilo != h.ID || se.Repo != "catalogo" {
		t.Fatalf("sesión: %+v %v", se, err)
	}
	// El segundo hilo sigue la cuenta; con nombre fijo no hay provisional.
	res2, err := e.tr.AbrirHilo(e.ctx, PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Agente: "shell", Nombre: "Notas"})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Hilo.Clave != "LS-H02" || res2.Hilo.Nombre != "Notas" || res2.Sesion != "" || res2.Hilo.Terminal != res2.Terminal {
		t.Fatalf("hilo con shell: %+v", res2)
	}
	if !strings.HasPrefix(res2.Terminal, "hilo2-sh") {
		t.Fatalf("terminal de la shell: %q", res2.Terminal)
	}
	// Y se encuentra por la clave.
	d, err := e.tr.DetalleHilo(e.ctx, "personal", "ls-h01")
	if err != nil || d.ID != h.ID || len(d.SesionesLista) != 1 || d.SesionesLista[0].ID != res.Sesion {
		t.Fatalf("detalle por clave: %+v %v", d, err)
	}
}

func TestAbrirHiloSinNombreNiMensajeQuedaProvisional(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	res, err := e.tr.AbrirHilo(e.ctx, PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Agente: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hilo.Nombre != "catalogo" {
		t.Fatalf("nombre provisional: %q", res.Hilo.Nombre)
	}
	mem, _ := e.tr.Memoria.De("personal")
	if v, ok, _ := mem.Meta(e.ctx, memoria.ClaveHiloNombreProvisional(res.Hilo.ID)); !ok || v != "catalogo" {
		t.Fatalf("el primer mensaje debe poder renombrarlo: %q %v", v, ok)
	}
	if auto, _ := e.tr.memoriaConversacion().HiloEsAuto(e.ctx, "personal", res.Hilo.ID); auto {
		t.Fatal("un hilo abierto a mano no es «creado solo»")
	}
}

func TestAbrirHiloValida(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	casos := []struct {
		nombre string
		p      PeticionAbrirHilo
		err    error
	}{
		{"agente raro", PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Agente: "vim"}, ErrPeticionSesion},
		{"repo ajeno", PeticionAbrirHilo{Workspace: "personal", Repo: "otro", Agente: "shell"}, ErrPeticionSesion},
		{"repo con ruta", PeticionAbrirHilo{Workspace: "personal", Repo: "../catalogo", Agente: "shell"}, ErrPeticionSesion},
		{"rama rara", PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Agente: "shell", Rama: "main"}, ErrPeticionSesion},
		{"rama propia sin repo", PeticionAbrirHilo{Workspace: "personal", Agente: "shell", Rama: RamaPropia}, ErrPeticionSesion},
		{"mensaje enorme", PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Mensaje: strings.Repeat("a", MaxMensajeHilo+1)}, ErrPeticionSesion},
		{"workspace desconocido", PeticionAbrirHilo{Workspace: "nada", Agente: "shell"}, ErrWorkspaceDesconocido},
	}
	for _, c := range casos {
		if _, err := e.tr.AbrirHilo(e.ctx, c.p); !errors.Is(err, c.err) {
			t.Errorf("%s: %v, quiero %v", c.nombre, err, c.err)
		}
	}
	hs, _ := e.tr.ListarHilos(e.ctx, "personal", "", "")
	if len(hs) != 0 {
		t.Fatalf("una petición inválida no deja hilos: %+v", hs)
	}
}

func TestAbrirHiloConRamaPropia(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	prep := &preparadorGit{}
	e.tr.Preparador = prep
	res, err := e.tr.AbrirHilo(e.ctx, PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Agente: "claude", Rama: RamaPropia, Nombre: "Pagos"})
	if err != nil {
		t.Fatal(err)
	}
	if len(prep.ids) != 1 || prep.ids[0] != "LS-H01" {
		t.Fatalf("la rama se pide con la clave del hilo: %v", prep.ids)
	}
	h := res.Hilo
	if !strings.HasPrefix(h.Rama, "hilo/") || h.Repo != "catalogo" || !strings.Contains(h.Carpeta, ".claude/worktrees/") {
		t.Fatalf("hilo con rama propia: %+v", h)
	}
	_, env := leerLanzamiento(t, h.Carpeta)
	if env["cwd"] != h.Carpeta {
		t.Fatalf("el agente arranca en el worktree: %v", env)
	}
	// Ya tiene rama propia: pedir otra choca.
	if _, _, err := e.tr.RamaPropiaHilo(e.ctx, "personal", h.Clave); !errors.Is(err, ErrHiloConRama) {
		t.Fatalf("segunda rama: %v", err)
	}
}

func TestRamaPropiaDeUnHiloEnLaRamaActual(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	prep := &preparadorGit{}
	e.tr.Preparador = prep
	res, err := e.tr.AbrirHilo(e.ctx, PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Agente: "shell", Nombre: "Checkout"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hilo.Rama != "main" {
		t.Fatalf("empieza en la rama actual: %+v", res.Hilo)
	}
	v, _, err := e.tr.RamaPropiaHilo(e.ctx, "personal", res.Hilo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(v.Rama, "hilo/") || v.Carpeta == e.repo {
		t.Fatalf("tras la rama propia: %+v", v)
	}
	// Una sesión nueva del hilo, sin carpeta, va a su worktree.
	r, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Hilo: v.Clave})
	if err != nil {
		t.Fatal(err)
	}
	if r.Sesion.Dir != v.Carpeta || r.Sesion.Repo != "catalogo" {
		t.Fatalf("la sesión no fue al worktree del hilo: %+v", r.Sesion)
	}
	// Un hilo fuera de un repo no tiene de dónde sacar rama.
	suelto, err := e.tr.AbrirHilo(e.ctx, PeticionAbrirHilo{Workspace: "personal", Agente: "shell", Nombre: "Raíz"})
	if err != nil {
		t.Fatal(err)
	}
	if suelto.Hilo.Repo != "" || suelto.Hilo.Rama != "" {
		t.Fatalf("hilo en la raíz: %+v", suelto.Hilo)
	}
	if _, _, err := e.tr.RamaPropiaHilo(e.ctx, "personal", suelto.Hilo.ID); !errors.Is(err, ErrPeticionSesion) {
		t.Fatalf("rama de un hilo sin repo: %v", err)
	}
}

func TestEstadosDelHiloYSemana(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	m := e.tr.memoriaConversacion()
	a, err := m.CrearHilo(e.ctx, "personal", "Uno", nil)
	if err != nil {
		t.Fatal(err)
	}
	pasos := []struct {
		nombre string
		f      func(context.Context, string, string) (HiloVista, error)
		quiero string
	}{
		{"terminar", e.tr.TerminarHilo, domain.HiloTerminado},
		{"confirmar", e.tr.ConfirmarHilo, domain.HiloConfirmado},
		{"reabrir", e.tr.ReabrirHilo, domain.HiloAbierto},
		{"confirmar de abierto", e.tr.ConfirmarHilo, domain.HiloConfirmado},
	}
	for _, p := range pasos {
		v, err := p.f(e.ctx, "personal", a.ID)
		if err != nil || v.Estado != p.quiero {
			t.Fatalf("%s: %+v %v", p.nombre, v.Estado, err)
		}
	}
	if _, err := e.tr.TerminarHilo(e.ctx, "personal", a.ID); !errors.Is(err, memoria.ErrHiloCerrado) {
		t.Fatalf("terminar un confirmado: %v", err)
	}

	// Un confirmado viejo no sale en la semana; uno reciente y los abiertos, sí.
	mem, _ := e.tr.Memoria.De("personal")
	viejo := domain.Hilo{ID: "viejo-1", Workspace: "personal", Nombre: "Viejo", Estado: domain.HiloConfirmado,
		Creado: time.Now().Add(-30 * 24 * time.Hour), Cerrado: time.Now().Add(-20 * 24 * time.Hour)}
	if err := mem.GuardarHilo(e.ctx, viejo); err != nil {
		t.Fatal(err)
	}
	abierto, err := m.CrearHilo(e.ctx, "personal", "Dos", nil)
	if err != nil {
		t.Fatal(err)
	}
	semana, err := e.tr.ListarHilosCon(e.ctx, FiltroHilos{Workspace: "personal", Semana: true})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, h := range semana {
		ids[h.ID] = true
	}
	if !ids[a.ID] || !ids[abierto.ID] || ids["viejo-1"] || len(semana) != 2 {
		t.Fatalf("semana: %v", ids)
	}
	if _, err := e.tr.ListarHilosCon(e.ctx, FiltroHilos{Workspace: "personal", Semana: true, Estado: "abierto"}); !errors.Is(err, ErrPeticionMemoria) {
		t.Fatalf("semana con estado: %v", err)
	}
}

func TestConvertirHiloConColumnaSpecYRama(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	res, err := e.tr.AbrirHilo(e.ctx, PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Agente: "shell", Nombre: "Checkout"})
	if err != nil {
		t.Fatal(err)
	}
	conv, err := e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{
		Workspace: "personal", Hilo: res.Hilo.Clave, Columna: "en-curso", Rama: "seguir",
		Spec: "Cobrar con tarjeta\n\nHecho cuando:\n- [ ] cobra", Autor: olga,
	})
	if err != nil {
		t.Fatal(err)
	}
	tj := conv.Tarjeta
	if tj.Estado != "en-curso" || len(tj.Spec) != 1 || len(tj.Repos) != 1 || tj.Repos[0].Rama != "main" || tj.Repos[0].Worktree != "h:"+e.repo {
		t.Fatalf("tarjeta: estado %q spec %d repos %+v avisos %v", tj.Estado, len(tj.Spec), tj.Repos, conv.Avisos)
	}
	if _, err := e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{Workspace: "personal", Hilo: res.Hilo.ID, Columna: "nada"}); !errors.Is(err, ErrPeticionMemoria) {
		t.Fatalf("columna que no existe: %v", err)
	}
	if _, err := e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{Workspace: "personal", Hilo: res.Hilo.ID, Rama: "otra"}); !errors.Is(err, ErrPeticionMemoria) {
		t.Fatalf("rama rara: %v", err)
	}
	if _, err := e.tr.ReabrirHilo(e.ctx, "personal", res.Hilo.ID); !errors.Is(err, memoria.ErrYaEsTarjeta) {
		t.Fatalf("reabrir un hilo que ya es tarjeta: %v", err)
	}
}

func TestConvertirHiloSinTableroCreaElPrimero(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	sin := e.ws
	sin.Nombre, sin.Tablero = "suelto", workspace.Tablero{}
	e.tr.UsarWorkspaces([]workspace.Workspace{e.ws, sin})
	llamado := 0
	e.tr.AsegurarTablero = func(ctx context.Context, nombre string) (workspace.Workspace, error) {
		llamado++
		if _, err := e.tr.Svc.NuevoTablero(ctx, "sue", "SUE", nombre, []string{"olga"}, olga); err != nil {
			return workspace.Workspace{}, err
		}
		ws, _ := e.tr.WorkspacePorNombre(nombre)
		ws.Tablero = workspace.Tablero{ID: "sue", Prefijo: "SUE"}
		e.tr.UsarWorkspaces([]workspace.Workspace{e.ws, ws})
		return ws, nil
	}
	h, err := e.tr.memoriaConversacion().CrearHilo(e.ctx, "suelto", "Primero", nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := e.tr.ListarHilos(e.ctx, "suelto", "", ""); len(v) != 1 || v[0].Clave != "SUELTO-H01" {
		t.Fatalf("sin tablero la clave lleva el nombre del workspace: %+v", v)
	}
	conv, err := e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{Workspace: "suelto", Hilo: h.ID, Autor: olga})
	if err != nil || llamado != 1 || conv.Tarjeta.Tablero != "sue" {
		t.Fatalf("conversión sin tablero: %+v %v (llamado %d)", conv.Tarjeta, err, llamado)
	}
}

func TestClaveDeHiloEnElRegistroVivo(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	h, err := e.tr.memoriaConversacion().CrearHilo(e.ctx, "personal", "Uno", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.tr.ClaveDeHilo("personal", h.ID); got != "LS-H01" {
		t.Fatalf("clave: %q", got)
	}
	if got := e.tr.ClaveDeHilo("personal", "nada"); got != "" {
		t.Fatalf("hilo que no existe: %q", got)
	}
	reg := agente.NuevoRegistro()
	reg.ClaveHilo = e.tr.ClaveDeHilo
	reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Hilo: h.ID})
	if s, _ := reg.Obtener("s1"); s.HiloClave != "LS-H01" {
		t.Fatalf("al registrar: %+v", s)
	}
	reg.Actualizar("s1", func(s *agente.Sesion) { s.Hilo = "" })
	if s, _ := reg.Obtener("s1"); s.HiloClave != "" {
		t.Fatalf("sin hilo: %+v", s)
	}
	reg.Actualizar("s1", func(s *agente.Sesion) { s.Hilo = h.ID })
	if s, _ := reg.Obtener("s1"); s.HiloClave != "LS-H01" {
		t.Fatalf("al cambiar de hilo: %+v", s)
	}
}
