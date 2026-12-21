package entornoapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	gitadapter "github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/limpieza"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

var yo = domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}

// conLimpieza monta el ciclo de vida sobre el mundo de prueba y lo sirve junto
// con las demás rutas del entorno.
func (m *mundo) conLimpieza(g app.ListadorWorktrees) *app.Limpieza {
	m.t.Helper()
	l := &app.Limpieza{Trabajo: m.tr, Entornos: m.ents, Git: g}
	mux := m.mux()
	RegistrarLimpieza(mux, l)
	m.srv.Close()
	m.srv = httptest.NewServer(mux)
	return l
}

func (m *mundo) mover(destino string) {
	m.t.Helper()
	if _, err := m.tr.Svc.Mover(context.Background(), "per", "PER-001", yo, destino); err != nil {
		m.t.Fatal(err)
	}
}

// reloj adelanta la hora que ven los entornos.
func (m *mundo) reloj(d time.Duration) {
	m.tr.Reloj = func() time.Time { return time.Now().Add(d) }
}

func (m *mundo) peticion(metodo, ruta string) (int, string) {
	m.t.Helper()
	req, err := http.NewRequest(metodo, m.srv.URL+ruta, nil)
	if err != nil {
		m.t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (m *mundo) dirEstado() string { return filepath.Join(m.estados, "personal", "per-001") }

func existe(p string) bool { _, err := os.Stat(p); return err == nil }

// Un entorno de una tarjeta que pasó a hecho queda apagado en el siguiente
// barrido; uno de una tarjeta en curso no se toca.
func TestBarridoApagaElEntornoDeUnaTarjetaHecha(t *testing.T) {
	m := montarMundo(t)
	m.receta(nil)
	lim := m.conLimpieza(nil)

	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	puerto := m.get(rutaEntorno).App.Puerto

	// En curso: el barrido no toca nada.
	m.mover("en-curso")
	if r := lim.Barrer(context.Background()); len(r.Acciones) != 0 || r.Revisadas != 1 {
		t.Fatalf("una tarjeta en curso no se toca: %+v", r)
	}
	if en := m.get(rutaEntorno); en.Estado != domain.EntornoListo {
		t.Fatalf("el entorno de una tarjeta en curso sigue listo: %+v", en)
	}

	// Hecho: el siguiente barrido lo apaga.
	m.mover("hecho")
	r := lim.Barrer(context.Background())
	if len(r.Acciones) != 1 || r.Acciones[0].Accion != domain.LimpiezaApagar || r.Acciones[0].Error != "" || r.Acciones[0].Estado != domain.EntornoApagado || r.Acciones[0].Tarjeta != "PER-001" {
		t.Fatalf("el barrido debía apagar el entorno: %+v", r)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoApagado || tj.ApagadoEn.IsZero() {
		t.Fatalf("la tarjeta no quedó apagada: %+v", tj)
	}
	if v := m.verbos(); !slices.Equal(v, []string{"up", "down"}) {
		t.Fatalf("la receta debía recibir un down: %v", v)
	}
	if slices.Contains(m.puertos.Todos(), puerto) {
		t.Fatal("apagar no soltó el puerto")
	}
	// Otro barrido: ya está apagado y es reciente, no hay nada que hacer.
	if r := lim.Barrer(context.Background()); len(r.Acciones) != 0 {
		t.Fatalf("un entorno apagado reciente no se toca: %+v", r)
	}
	// Lo mismo por la API, que además sirve para pedir un barrido ahora.
	c, cuerpo := m.peticion("POST", "/api/entornos/limpieza")
	var rb app.ResultadoBarrido
	if c != 200 || json.Unmarshal([]byte(cuerpo), &rb) != nil || rb.Revisadas != 1 || rb.Acciones == nil || len(rb.Acciones) != 0 {
		t.Fatalf("POST /api/entornos/limpieza: %d %s", c, cuerpo)
	}
}

// Un entorno que llegó a hecho y sigue en marcha porque nadie lo apagó antes de
// reiniciar el daemon también se apaga (el huérfano de una receta se retoma y se
// baja con su down).
func TestBarridoApagaLoQueUnDaemonAnteriorDejoEnMarcha(t *testing.T) {
	m := montarMundo(t)
	m.receta(nil)
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	m.reiniciar()
	lim := m.conLimpieza(nil)
	m.mover("descartada")
	r := lim.Barrer(context.Background())
	if len(r.Acciones) != 1 || r.Acciones[0].Accion != domain.LimpiezaApagar || r.Acciones[0].Error != "" {
		t.Fatalf("barrido: %+v", r)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoApagado {
		t.Fatalf("la tarjeta: %+v", tj)
	}
}

// El entorno apagado se destruye a los N días (7 por defecto) y su carpeta de
// estado se va con él; el worktree no se toca.
func TestBarridoDestruyeElEntornoApagadoALosNDias(t *testing.T) {
	m := montarMundo(t)
	m.receta(nil)
	lim := m.conLimpieza(nil)
	m.post(rutaEntorno+"/up", `{"esperar":true}`)
	m.mover("hecho")
	lim.Barrer(context.Background()) // apaga
	if !existe(m.dirEstado()) {
		t.Fatal("el entorno apagado conserva su carpeta de estado")
	}

	m.reloj(6 * 24 * time.Hour)
	if r := lim.Barrer(context.Background()); len(r.Acciones) != 0 {
		t.Fatalf("a los 6 días todavía no: %+v", r)
	}
	m.reloj(8 * 24 * time.Hour)
	r := lim.Barrer(context.Background())
	if len(r.Acciones) != 1 || r.Acciones[0].Accion != domain.LimpiezaDestruir || r.Acciones[0].Estado != domain.EntornoVacio || r.Acciones[0].Error != "" {
		t.Fatalf("a los 8 días se destruye: %+v", r)
	}
	if existe(m.dirEstado()) {
		t.Fatal("destruir no borró la carpeta de estado")
	}
	if !existe(filepath.Join(m.wt, "receta.sh")) {
		t.Fatal("destruir el entorno no debe tocar el worktree de la tarjeta")
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoVacio {
		t.Fatalf("la tarjeta tras destruir: %+v", tj)
	}
	if r := lim.Barrer(context.Background()); len(r.Acciones) != 0 || r.Revisadas != 0 {
		t.Fatalf("ya destruido, no queda nada: %+v", r)
	}
}

// Los días se configuran por workspace; -1 desactiva la destrucción por tiempo.
func TestLosDiasDeDestruccionSeConfiguranPorWorkspace(t *testing.T) {
	for _, c := range []struct {
		dias     int
		adelanto time.Duration
		quiero   int // acciones
	}{
		{2, 3 * 24 * time.Hour, 1},
		{30, 20 * 24 * time.Hour, 0},
		{domain.NuncaDestruir, 900 * 24 * time.Hour, 0},
	} {
		t.Run(fmt.Sprintf("dias=%d", c.dias), func(t *testing.T) {
			m := montarMundo(t)
			m.receta(nil)
			ws, _ := m.tr.Workspace("per")
			ws.Limpieza.DestruirDias = c.dias
			m.tr.UsarWorkspaces([]workspace.Workspace{ws})
			lim := m.conLimpieza(nil)
			m.post(rutaEntorno+"/up", `{"esperar":true}`)
			m.mover("hecho")
			lim.Barrer(context.Background())
			m.reloj(c.adelanto)
			if r := lim.Barrer(context.Background()); len(r.Acciones) != c.quiero {
				t.Fatalf("%+v", r)
			}
		})
	}
}

// Un entorno apagado a mano en una tarjeta que sigue en curso no se destruye
// nunca por tiempo: sus datos pueden hacer falta.
func TestElEntornoApagadoDeUnaTarjetaEnCursoNoSeDestruye(t *testing.T) {
	m := montarMundo(t)
	m.receta(nil)
	lim := m.conLimpieza(nil)
	m.mover("en-curso")
	m.post(rutaEntorno+"/up", `{"esperar":true}`)
	m.post(rutaEntorno+"/down", "")
	m.reloj(400 * 24 * time.Hour)
	if r := lim.Barrer(context.Background()); len(r.Acciones) != 0 {
		t.Fatalf("no se destruye lo de una tarjeta en curso: %+v", r)
	}
	if !existe(m.dirEstado()) {
		t.Fatal("se borró la carpeta de estado")
	}
}

// Al archivar la tarjeta, su entorno se destruye sin esperar, esté como esté.
func TestArchivarDestruyeElEntorno(t *testing.T) {
	m := montarMundo(t)
	m.receta(nil)
	lim := m.conLimpieza(nil)
	m.mover("en-curso")
	m.post(rutaEntorno+"/up", `{"esperar":true}`)

	en, err := lim.Archivar(context.Background(), "per", "PER-001")
	if err != nil || en.Estado != domain.EntornoVacio {
		t.Fatalf("archivar: %+v %v", en, err)
	}
	if existe(m.dirEstado()) {
		t.Fatal("archivar no borró la carpeta de estado")
	}
	if v := m.verbos(); !slices.Equal(v, []string{"up", "down"}) {
		t.Fatalf("archivar debía apagar antes: %v", v)
	}
	// Sin entorno no hay nada que hacer y no es un error.
	if en, err := lim.Archivar(context.Background(), "per", "PER-001"); err != nil || en.Estado != domain.EntornoVacio {
		t.Fatalf("archivar sin entorno: %+v %v", en, err)
	}
	if _, err := lim.Archivar(context.Background(), "per", "PER-099"); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Fatalf("una tarjeta que no existe: %v", err)
	}
}

// Un fallo al apagar una tarjeta no detiene el barrido, queda dicho y se
// reintenta en el siguiente.
func TestUnFalloDeApagadoQuedaDichoYSeReintenta(t *testing.T) {
	m := montarMundo(t)
	m.receta(nil)
	lim := m.conLimpieza(nil)
	m.post(rutaEntorno+"/up", `{"esperar":true}`)
	m.mover("hecho")
	// La receta ya no está: el down del entorno en marcha falla.
	if err := os.Rename(filepath.Join(m.wt, "receta.sh"), filepath.Join(m.wt, "receta.sh.bak")); err != nil {
		t.Fatal(err)
	}
	r := lim.Barrer(context.Background())
	if len(r.Acciones) != 1 || r.Acciones[0].Error == "" || r.Acciones[0].Estado != "" {
		t.Fatalf("debía quedar el error: %+v", r)
	}
	if err := os.Rename(filepath.Join(m.wt, "receta.sh.bak"), filepath.Join(m.wt, "receta.sh")); err != nil {
		t.Fatal(err)
	}
	r = lim.Barrer(context.Background())
	if len(r.Acciones) != 1 || r.Acciones[0].Error != "" || r.Acciones[0].Estado != domain.EntornoApagado {
		t.Fatalf("el siguiente barrido lo reintenta: %+v", r)
	}
}

func (m *mundo) listaHuerfanos() app.ListaHuerfanos {
	m.t.Helper()
	var l app.ListaHuerfanos
	if c := pedir(m.t, m.srv, "/api/entornos/huerfanos", &l); c != 200 {
		m.t.Fatalf("GET huérfanos: %d", c)
	}
	return l
}

func porTipo(l app.ListaHuerfanos, tipo string) []limpieza.Huerfano {
	var out []limpieza.Huerfano
	for _, h := range l.Huerfanos {
		if h.Tipo == tipo {
			out = append(out, h)
		}
	}
	return out
}

func conNombre(hs []limpieza.Huerfano, nombre string) (limpieza.Huerfano, bool) {
	for _, h := range hs {
		if h.Nombre == nombre {
			return h, true
		}
	}
	return limpieza.Huerfano{}, false
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=prueba", "-c", "user.email=prueba@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// Las carpetas vitrina-arena-* y los worktrees arena/* de antes se listan como
// huérfanos de solo registro y no se tocan: ni el barrido, ni la API de borrado.
func TestLasArenasAnterioresSeListanYNoSeTocan(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("falta git")
	}
	m := montarMundo(t)
	ws, _ := m.tr.Workspace("per")
	repo := filepath.Join(ws.Raiz, "api")
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "inicio")
	// Un worktree de una arena anterior (rama arena/*), uno con nombre de arena y
	// otro normal que no es una arena.
	wtRama := filepath.Join(ws.Raiz, "api-wt-prueba")
	git(t, repo, "worktree", "add", "-q", "-b", "arena/prueba", wtRama)
	wtNombre := filepath.Join(ws.Raiz, "api-arena-qa")
	git(t, repo, "worktree", "add", "-q", "-b", "feat/otra", wtNombre)
	wtNormal := filepath.Join(ws.Raiz, "api-wt-normal")
	git(t, repo, "worktree", "add", "-q", "-b", "feat/normal", wtNormal)
	// Las 17 carpetas vitrina-arena-N, con algo dentro.
	var carpetas []string
	for i := 1; i <= 17; i++ {
		d := filepath.Join(ws.Raiz, fmt.Sprintf("vitrina-arena-%d", i))
		if err := os.MkdirAll(filepath.Join(d, "datos"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "datos", "x.sql"), []byte("importante"), 0o644); err != nil {
			t.Fatal(err)
		}
		carpetas = append(carpetas, d)
	}
	lim := m.conLimpieza(gitadapter.Cliente{})

	l := m.listaHuerfanos()
	arenas := porTipo(l, limpieza.TipoArena)
	if len(arenas) != 17+2 {
		t.Fatalf("hay %d arenas, quiero 19: %+v", len(arenas), arenas)
	}
	for _, h := range arenas {
		if h.Borrable || h.Origen != limpieza.OrigenAjeno || h.ID == "" || h.Motivo == "" {
			t.Fatalf("una arena es solo registro y ajena: %+v", h)
		}
	}
	for _, n := range []string{"vitrina-arena-1", "vitrina-arena-17", "api-wt-prueba", "api-arena-qa"} {
		if _, ok := conNombre(arenas, n); !ok {
			t.Errorf("falta %s en la lista", n)
		}
	}
	if h, _ := conNombre(arenas, "api-wt-prueba"); h.Rama != "arena/prueba" || h.Repo != "api" {
		t.Errorf("el worktree de rama arena/* debe decir su repo y rama: %+v", h)
	}
	if _, ok := conNombre(arenas, "api-wt-normal"); ok {
		t.Error("un worktree normal no es una arena")
	}
	if _, ok := conNombre(arenas, "api"); ok {
		t.Error("el checkout principal del repo no es una arena")
	}

	// Borrar una arena por la API: 409 y nada se toca.
	for _, h := range arenas {
		if c, cuerpo := m.peticion("DELETE", "/api/entornos/huerfanos/"+h.ID); c != http.StatusConflict || !strings.Contains(cuerpo, "no borra lo que no creó") {
			t.Fatalf("borrar la arena %s: %d %s, quiero 409", h.Nombre, c, cuerpo)
		}
	}
	// Ni un id inventado, ni una ruta, ni un intento de salir de la carpeta llegan a borrar algo.
	for _, id := range []string{"inventado", "..%2F..%2Fetc", url(carpetas[0]), "0000000000000000"} {
		if c, _ := m.peticion("DELETE", "/api/entornos/huerfanos/"+id); c != http.StatusNotFound && c != http.StatusMovedPermanently {
			t.Fatalf("DELETE %s: %d, quiero 404", id, c)
		}
	}
	// El barrido tampoco las toca, aunque pasen los días. Para que barra de
	// verdad, la tarjeta tiene un entorno levantado y terminada: el primer
	// barrido lo apaga y, con más días, el siguiente lo destruye; ninguna de las
	// dos acciones es sobre otra cosa que sobre esa tarjeta.
	m.receta(nil)
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	m.mover("hecho")
	m.reloj(400 * 24 * time.Hour)
	r1 := lim.Barrer(context.Background())
	m.reloj(800 * 24 * time.Hour)
	r2 := lim.Barrer(context.Background())
	if len(r1.Acciones) != 1 || r1.Acciones[0].Accion != domain.LimpiezaApagar || r1.Acciones[0].Tarjeta != "PER-001" || r1.Acciones[0].Error != "" {
		t.Fatalf("el primer barrido debía apagar el entorno de la tarjeta, y solo eso: %+v", r1)
	}
	if len(r2.Acciones) != 1 || r2.Acciones[0].Accion != domain.LimpiezaDestruir || r2.Acciones[0].Tarjeta != "PER-001" || r2.Acciones[0].Error != "" {
		t.Fatalf("el segundo barrido debía destruir el entorno de la tarjeta, y solo eso: %+v", r2)
	}

	for _, d := range carpetas {
		if b, err := os.ReadFile(filepath.Join(d, "datos", "x.sql")); err != nil || string(b) != "importante" {
			t.Fatalf("se tocó %s: %v", d, err)
		}
	}
	for _, d := range []string{wtRama, wtNombre, wtNormal} {
		if !existe(filepath.Join(d, ".git")) {
			t.Fatalf("se tocó el worktree %s", d)
		}
	}
	if len(porTipo(m.listaHuerfanos(), limpieza.TipoArena)) != 19 {
		t.Fatal("la lista de arenas cambió")
	}
}

func url(s string) string { return strings.ReplaceAll(s, "/", "%2F") }

// Lo que amnesia creó y ya no tiene tarjeta (carpetas de estado, proyectos de
// Compose) se lista como borrable y se borra por id; lo de una tarjeta que
// existe, lo de otro workspace y lo que no tiene el nombre de amnesia, no.
func TestLosHuerfanosDeAmnesiaSeListanYSeBorranPorId(t *testing.T) {
	m := montarMundo(t)
	dk := falso.NuevoDocker()
	m.dk = dk
	m.ents.Cerrar()
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents
	m.conLimpieza(nil)

	// Carpetas de estado: de la tarjeta que existe, de una que ya no, y las internas.
	crear := func(rel string) string {
		d := filepath.Join(m.estados, "personal", rel)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "proceso.log"), []byte("log"), 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	vivo, sobra := crear("per-001"), crear("per-099")
	interna := crear(".pm-logs")
	ajenoWS := filepath.Join(m.estados, "otro-workspace", "x-1") // de un workspace que este daemon no tiene
	if err := os.MkdirAll(ajenoWS, 0o755); err != nil {
		t.Fatal(err)
	}

	// Proyectos de Compose: uno sin tarjeta, otro con ella, uno de otro workspace
	// (Docker se comparte con otros amnesia) y uno etiquetado pero con otro nombre.
	levantar := func(proyecto, ws, tarjeta string) {
		f := filepath.Join(t.TempDir(), "compose.yaml")
		y := fmt.Sprintf("services:\n  db:\n    image: postgres\n    labels:\n      amnesia.workspace: %s\n      amnesia.tarjeta: %s\n", ws, tarjeta)
		if err := os.WriteFile(f, []byte(y), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := dk.Up(context.Background(), docker.Orden{Proyecto: proyecto, Archivos: []string{f}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	huerfanoCompose := nivel.NombreProyecto("personal", "per-098")
	levantar(huerfanoCompose, "personal", "PER-098")
	levantar(nivel.NombreProyecto("personal", "per-001"), "personal", "PER-001")
	levantar(nivel.NombreProyecto("otro", "x-1"), "otro", "X-1")
	levantar("mio-etiquetado-igual", "personal", "PER-097")

	l := m.listaHuerfanos()
	estados, composes := porTipo(l, limpieza.TipoEstado), porTipo(l, limpieza.TipoCompose)
	if len(estados) != 1 || estados[0].Nombre != "per-099" || estados[0].Ruta != sobra || !estados[0].Borrable || estados[0].Origen != limpieza.OrigenAmnesia || estados[0].Workspace != "personal" {
		t.Fatalf("estados: %+v", estados)
	}
	if len(composes) != 1 || composes[0].Nombre != huerfanoCompose || !composes[0].Borrable {
		t.Fatalf("compose: %+v", composes)
	}
	if len(porTipo(l, limpieza.TipoArena)) != 0 {
		t.Fatalf("no hay arenas: %+v", l)
	}

	if c, _ := m.peticion("DELETE", "/api/entornos/huerfanos/"+estados[0].ID); c != 200 {
		t.Fatalf("borrar el estado huérfano: %d", c)
	}
	if existe(sobra) {
		t.Fatal("no se borró la carpeta de estado huérfana")
	}
	for _, d := range []string{vivo, interna, ajenoWS} {
		if !existe(d) {
			t.Fatalf("se borró %s, que no es un huérfano de este daemon", d)
		}
	}
	if c, cuerpo := m.peticion("DELETE", "/api/entornos/huerfanos/"+estados[0].ID); c != http.StatusNotFound {
		t.Fatalf("borrarlo otra vez: %d %s, quiero 404", c, cuerpo)
	}

	if c, _ := m.peticion("DELETE", "/api/entornos/huerfanos/"+composes[0].ID); c != 200 {
		t.Fatalf("borrar el proyecto huérfano: %d", c)
	}
	if got := dk.Proyectos(); slices.Contains(got, huerfanoCompose) || len(got) != 3 {
		t.Fatalf("proyectos tras borrar: %v", got)
	}
	baja := false
	for _, ll := range dk.Llamadas() {
		if ll.Verbo == "down" && ll.Proyecto == huerfanoCompose && ll.Volumenes {
			baja = true
		}
	}
	if !baja {
		t.Fatal("el proyecto debía bajarse con sus volúmenes")
	}
	if l := m.listaHuerfanos(); len(l.Huerfanos) != 0 {
		t.Fatalf("ya no sobra nada: %+v", l)
	}
}

// Sin Docker, la lista lo dice y lo demás se lista igual.
func TestLosHuerfanosSinDockerLoDicenEnLosAvisos(t *testing.T) {
	m := montarMundo(t)
	dk := falso.NuevoDocker()
	dk.Motivo = "no hay Docker (prueba)"
	m.dk = &dockerSinListado{dk}
	m.ents.Cerrar()
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents
	m.conLimpieza(nil)
	if err := os.MkdirAll(filepath.Join(m.estados, "personal", "per-077"), 0o755); err != nil {
		t.Fatal(err)
	}
	l := m.listaHuerfanos()
	if len(porTipo(l, limpieza.TipoEstado)) != 1 {
		t.Fatalf("el estado huérfano se lista aunque no haya Docker: %+v", l)
	}
	if len(l.Avisos) != 1 || !strings.Contains(l.Avisos[0], "Docker Compose") {
		t.Fatalf("avisos: %v", l.Avisos)
	}
}

// dockerSinListado es un Docker que se reconoce como Listador pero no responde.
type dockerSinListado struct{ *falso.Docker }

func (dockerSinListado) ProyectosAmnesia(context.Context) ([]docker.ProyectoAmnesia, error) {
	return nil, &docker.SinDocker{Motivo: "no hay Docker (prueba)"}
}

// Una carpeta de estado que alguien reemplazó por un enlace no es un huérfano:
// ni se lista ni se borra lo que hay al otro lado.
func TestUnEnlaceNoEsUnEstadoHuerfano(t *testing.T) {
	m := montarMundo(t)
	m.conLimpieza(nil)
	fuera := t.TempDir()
	if err := os.WriteFile(filepath.Join(fuera, "mio.txt"), []byte("mío"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirWS := filepath.Join(m.estados, "personal")
	if err := os.MkdirAll(dirWS, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fuera, filepath.Join(dirWS, "per-088")); err != nil {
		t.Skip("sin enlaces simbólicos")
	}
	// Un enlace nunca es una carpeta de estado: ni se lista ni se borra.
	if l := m.listaHuerfanos(); len(porTipo(l, limpieza.TipoEstado)) != 0 {
		t.Fatalf("un enlace no es un huérfano: %+v", l)
	}
	if !existe(filepath.Join(fuera, "mio.txt")) {
		t.Fatal("se tocó lo de fuera")
	}
}

// bufferLog es un writer seguro entre goroutines para leer lo que se logueó.
type bufferLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *bufferLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *bufferLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Un workspace cuyo tablero no se puede leer no se salta en silencio: queda en el
// resultado del barrido y en el log (una vez mientras no cambie), y los demás
// workspaces se barren igual.
func TestBarridoDiceQueWorkspaceNoPudoRevisar(t *testing.T) {
	m := montarMundo(t)
	m.receta(nil)
	lim := m.conLimpieza(nil)
	logs := &bufferLog{}
	lim.Log = slog.New(slog.NewTextHandler(logs, nil))
	m.post(rutaEntorno+"/up", `{"esperar":true}`)
	m.mover("hecho")

	// Un segundo workspace cuyo tablero no existe en el hub.
	m.tr.UsarWorkspaces(append(m.tr.Workspaces(), workspace.Workspace{
		Nombre: "roto", Host: "mi-host", Raiz: t.TempDir(),
		Tablero: workspace.Tablero{ID: "no-existe", Prefijo: "NO"},
	}))

	r := lim.Barrer(context.Background())
	var roto *app.AccionBarrido
	apagadas := 0
	for i, a := range r.Acciones {
		switch {
		case a.Workspace == "roto":
			roto = &r.Acciones[i]
		case a.Accion == domain.LimpiezaApagar && a.Tarjeta == "PER-001" && a.Error == "":
			apagadas++
		}
	}
	if roto == nil || roto.Tarjeta != "" || roto.Accion != "" || !strings.Contains(roto.Error, "no se revisaron sus entornos") {
		t.Fatalf("el workspace que no se pudo leer debía quedar dicho en el resultado: %+v", r)
	}
	if apagadas != 1 {
		t.Fatalf("los demás workspaces se barren igual: %+v", r)
	}
	if n := strings.Count(logs.String(), "workspace=roto"); n != 1 {
		t.Fatalf("el fallo debía loguearse una vez, salió %d veces:\n%s", n, logs.String())
	}
	// Otro barrido con el mismo fallo: se sigue diciendo en el resultado, no en el log.
	r = lim.Barrer(context.Background())
	if len(r.Acciones) != 1 || r.Acciones[0].Workspace != "roto" {
		t.Fatalf("el segundo barrido debía repetir el aviso en el resultado: %+v", r)
	}
	if n := strings.Count(logs.String(), "workspace=roto"); n != 1 {
		t.Fatalf("el mismo fallo no debe llenar el log: %d líneas\n%s", n, logs.String())
	}
}

// El daemon barre solo: Correr hace un barrido tras Inicial y otros cada Cada, y
// vuelve al cancelar el contexto.
func TestCorrerBarreSoloYVuelveAlCancelar(t *testing.T) {
	m := montarMundo(t)
	m.receta(nil)
	lim := m.conLimpieza(nil)
	lim.Inicial, lim.Cada = 5*time.Millisecond, 5*time.Millisecond
	m.post(rutaEntorno+"/up", `{"esperar":true}`)
	m.mover("hecho")

	var barridos atomic.Int32
	lim.AlBarrer = func() { barridos.Add(1) }
	ctx, cancelar := context.WithCancel(context.Background())
	hecho := make(chan struct{})
	go func() { lim.Correr(ctx); close(hecho) }()
	t.Cleanup(func() { cancelar(); <-hecho })

	limite := time.Now().Add(10 * time.Second)
	for m.tarjeta().Estado != domain.EntornoApagado || barridos.Load() < 3 {
		if time.Now().After(limite) {
			t.Fatalf("Correr no barrió solo: estado %q, %d barridos", m.tarjeta().Estado, barridos.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancelar()
	select {
	case <-hecho:
	case <-time.After(5 * time.Second):
		t.Fatal("Correr no volvió al cancelar el contexto")
	}
}

// Un entorno compose que se apagó con down ya no tiene contenedores pero conserva
// sus volúmenes; si su tarjeta desaparece, lo único que lo delata es su carpeta
// de estado. Borrar ese huérfano baja también el proyecto con sus volúmenes; si
// Docker no responde la carpeta se queda para reintentar, y una carpeta que no era
// de un compose no toca Docker.
func TestBorrarElEstadoHuerfanoDeUnComposeBajaSusVolumenes(t *testing.T) {
	m := montarMundo(t)
	dk := &dockerCaido{Docker: falso.NuevoDocker()}
	m.dk = dk
	m.ents.Cerrar()
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents
	m.conLimpieza(nil)

	crear := func(slug string, conOverride bool) string {
		d := filepath.Join(m.estados, "personal", slug)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if conOverride {
			if err := os.WriteFile(filepath.Join(d, nivel.NombreOverride), []byte("services: {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	compose, plano := crear("per-098", true), crear("per-099", false)
	// La base de comparación (E3.6) vive en <slug>/base con su propio override y
	// su propio proyecto: sus volúmenes tampoco tienen otro rastro en amnesia.
	if err := os.MkdirAll(filepath.Join(compose, "base"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(compose, "base", nivel.NombreOverride), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bajadas := func(proyecto string) int {
		n := 0
		for _, ll := range dk.Llamadas() {
			if ll.Verbo == "down" && ll.Proyecto == proyecto && ll.Volumenes {
				n++
			}
		}
		return n
	}
	proyecto := nivel.NombreProyecto("personal", "per-098")
	proyectoBase := nivel.NombreProyecto("personal", "per-098"+app.SufijoBase)

	l := m.listaHuerfanos()
	pc, ok1 := conNombre(porTipo(l, limpieza.TipoEstado), "per-098")
	pp, ok2 := conNombre(porTipo(l, limpieza.TipoEstado), "per-099")
	if !ok1 || !ok2 {
		t.Fatalf("faltan huérfanos de estado: %+v", l)
	}
	if !strings.Contains(pc.Motivo, "volúmenes") || strings.Contains(pp.Motivo, "volúmenes") {
		t.Fatalf("solo el de un compose debe avisar de los volúmenes:\n%q\n%q", pc.Motivo, pp.Motivo)
	}

	// Docker caído: no se borra nada, y se dice como «no disponible».
	dk.caido.Store(true)
	if c, cuerpo := m.peticion("DELETE", "/api/entornos/huerfanos/"+pc.ID); c != http.StatusServiceUnavailable {
		t.Fatalf("con Docker caído: %d %s, quiero 503", c, cuerpo)
	}
	if !existe(compose) {
		t.Fatal("con Docker caído la carpeta debía quedarse: es lo único que apunta a los volúmenes")
	}
	// Con Docker de vuelta, se bajan los volúmenes y se borra la carpeta.
	dk.caido.Store(false)
	if c, cuerpo := m.peticion("DELETE", "/api/entornos/huerfanos/"+pc.ID); c != 200 {
		t.Fatalf("borrar el huérfano de un compose: %d %s", c, cuerpo)
	}
	if existe(compose) || bajadas(proyecto) != 1 {
		t.Fatalf("debía borrar la carpeta y bajar el proyecto con sus volúmenes (existe=%v, bajadas=%d)", existe(compose), bajadas(proyecto))
	}
	if bajadas(proyectoBase) != 1 {
		t.Fatalf("debía bajar también el proyecto de la base de comparación con sus volúmenes (bajadas=%d)", bajadas(proyectoBase))
	}
	// La carpeta sin override no toca Docker.
	antes := len(dk.Llamadas())
	if c, cuerpo := m.peticion("DELETE", "/api/entornos/huerfanos/"+pp.ID); c != 200 || existe(plano) {
		t.Fatalf("borrar el huérfano plano: %d %s", c, cuerpo)
	}
	if got := dk.Llamadas()[antes:]; len(got) != 0 {
		t.Fatalf("una carpeta que no era de un compose no debe llamar a Docker: %+v", got)
	}
}
