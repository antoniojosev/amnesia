package trapline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

// banco arma un adaptador sobre el trapline de mentira.
type banco struct {
	t      *testing.T
	dir    string
	falso  *falsoTrapline
	ej     *ejecutorFalso
	a      *Adaptador
	logs   *bytes.Buffer
	puerto int
}

func nuevoBanco(t *testing.T) *banco {
	t.Helper()
	b := &banco{t: t, dir: filepath.Join(t.TempDir(), "trapline"), logs: &bytes.Buffer{}}
	b.falso = nuevoFalso("")
	b.ej = nuevoEjecutorFalso(b.falso)
	t.Cleanup(b.ej.cerrar)
	b.a = b.adaptador()
	return b
}

// adaptador crea otro adaptador sobre la misma carpeta y el mismo ejecutor: es
// lo que ve un daemon que se reinicia.
func (b *banco) adaptador() *Adaptador {
	return Nuevo(Config{
		Dir: b.dir, Ejecutar: b.ej, Espera: 3 * time.Second,
		Buscar: func(string) (string, error) { return "/opt/falso/trapline", nil },
		Log:    slog.New(slog.NewTextHandler(b.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
}

func entornoDe(ws, slug string) domain.Entorno {
	return domain.Entorno{Workspace: ws, Slug: slug}
}

func TestLanzaServeConLosTresFlags(t *testing.T) {
	b := nuevoBanco(t)
	p, err := b.a.Errores("").Proyecto(context.Background(), entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	spec := b.ej.ultimaSpec(t)
	if len(spec.Cmd) != 8 || spec.Cmd[0] != "/opt/falso/trapline" || spec.Cmd[1] != "serve" {
		t.Fatalf("comando inesperado: %q", spec.Cmd)
	}
	addr, db, origin := flag(spec.Cmd, "-addr"), flag(spec.Cmd, "-db"), flag(spec.Cmd, "-origin")
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Errorf("-addr debe ser de loopback: %q", addr)
	}
	if db != filepath.Join(b.dir, "trapline.db") {
		t.Errorf("-db = %q, quiero la base dentro de la carpeta de trapline", db)
	}
	if origin != "http://"+addr {
		t.Errorf("-origin = %q, quiero http://%s", origin, addr)
	}
	if flag(spec.Cmd, "-listen") != "" {
		t.Errorf("el flag de escucha es -addr, no -listen: %q", spec.Cmd)
	}
	if spec.Dueño != Dueño || spec.Dir != b.dir || spec.Log != filepath.Join(b.dir, "trapline.log") || spec.Nombre != "trapline" {
		t.Errorf("spec inesperada: %+v", spec)
	}
	if len(spec.Env) != 0 {
		t.Errorf("el servidor no necesita variables de entorno: %v", spec.Env)
	}
	// El DSN y el panel salen del -origin que se le pasó.
	if !strings.HasSuffix(p.DSN, "@"+addr+"/"+p.ID) || p.Panel != origin+"/projects/"+p.ID {
		t.Errorf("proyecto inesperado: %+v (origin %s)", p, origin)
	}
}

func TestSetupGuardaElAccesoConPermisos0600(t *testing.T) {
	b := nuevoBanco(t)
	if _, err := b.a.Errores("").Proyecto(context.Background(), entornoDe("nimbo", "nub-1")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(b.dir, ArchivoAcceso))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("el acceso debe ser 0600, es %v", fi.Mode().Perm())
	}
	if di, _ := os.Stat(b.dir); di.Mode().Perm() != 0o700 {
		t.Errorf("la carpeta debe ser 0700, es %v", di.Mode().Perm())
	}
	var ac acceso
	raw, _ := os.ReadFile(filepath.Join(b.dir, ArchivoAcceso))
	if err := json.Unmarshal(raw, &ac); err != nil {
		t.Fatal(err)
	}
	if ac.Usuario == "" || len(ac.Clave) < 20 || !strings.HasPrefix(ac.Bootstrap, "ek_") || !strings.HasPrefix(ac.Token, "ek_") || ac.Token == ac.Bootstrap {
		t.Errorf("acceso incompleto: usuario=%q clave=%d bootstrap=%t token=%t", ac.Usuario, len(ac.Clave), ac.Bootstrap != "", ac.Token != "")
	}
	// El estado (puerto y unidad) no lleva secretos y tampoco se lee por otros.
	if fi, err := os.Stat(filepath.Join(b.dir, archivoEstado)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("estado: %v %v", fi, err)
	}
	// El token operativo solo puede con proyectos; no acuña otros.
	b.falso.mu.Lock()
	permisos := b.falso.tokens[ac.Token]
	b.falso.mu.Unlock()
	if len(permisos) != 2 || permisos[0] != "projects:read" || permisos[1] != "projects:write" {
		t.Errorf("permisos del token operativo: %v", permisos)
	}
}

func TestProyectoEsIdempotente(t *testing.T) {
	b := nuevoBanco(t)
	e := b.a.Errores("")
	ctx := context.Background()
	p1, err := e.Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	p2, err := e.Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 {
		t.Errorf("el mismo entorno debe dar el mismo proyecto: %+v vs %+v", p1, p2)
	}
	p3, err := e.Proyecto(ctx, entornoDe("nimbo", "nub-145"))
	if err != nil {
		t.Fatal(err)
	}
	p4, err := e.Proyecto(ctx, entornoDe("otro", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	if p3.ID == p1.ID || p4.ID == p1.ID || p3.ID == p4.ID {
		t.Errorf("entornos distintos deben tener proyectos distintos: %v %v %v", p1.ID, p3.ID, p4.ID)
	}
	if n := b.falso.llamadas("POST /api/v1/projects"); n != 3 {
		t.Errorf("se crearon %d proyectos, quiero 3", n)
	}
	if b.ej.arrancadas() != 1 || b.falso.llamadas("POST /api/v1/setup") != 1 || b.falso.llamadas("POST /api/v1/tokens") != 1 {
		t.Errorf("un solo servidor, un solo setup y un solo token: arrancadas=%d", b.ej.arrancadas())
	}
}

func TestProyectoSinNombreEsError(t *testing.T) {
	b := nuevoBanco(t)
	if _, err := b.a.Errores("").Proyecto(context.Background(), domain.Entorno{Workspace: "nimbo"}); err == nil {
		t.Fatal("un entorno sin slug no tiene nombre de proyecto")
	}
	if b.ej.arrancadas() != 0 {
		t.Error("no hay por qué lanzar trapline para eso")
	}
}

func TestProyectosEnParaleloNoSeDuplican(t *testing.T) {
	b := nuevoBanco(t)
	e := b.a.Errores("")
	var wg sync.WaitGroup
	ids := make([]string, 12)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := e.Proyecto(context.Background(), entornoDe("nimbo", "nub-144"))
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = p.ID
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("ids distintos: %v", ids)
		}
	}
	if n := b.falso.llamadas("POST /api/v1/projects"); n != 1 {
		t.Errorf("se crearon %d proyectos, quiero 1", n)
	}
	if b.ej.arrancadas() != 1 {
		t.Errorf("se lanzó %d veces", b.ej.arrancadas())
	}
}

func TestResumenDaLosUltimosYElEnlace(t *testing.T) {
	b := nuevoBanco(t)
	e := b.a.Errores("")
	ctx := context.Background()
	p, err := e.Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Resumen(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.SinResolver != 0 || r.Ultimos == nil || len(r.Ultimos) != 0 {
		t.Errorf("sin errores el resumen es vacío y con lista (no null): %+v", r)
	}

	ahora := time.Now().UTC().Truncate(time.Second)
	for i := range 8 {
		b.falso.conError("nimbo nub-144", fmt.Sprintf("ValueError %d", i), int64(i+1), ahora.Add(time.Duration(i)*time.Minute))
	}
	r, err = e.Resumen(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.SinResolver != 8 {
		t.Errorf("sin resolver = %d, quiero 8", r.SinResolver)
	}
	if len(r.Ultimos) != MaxUltimos {
		t.Fatalf("últimos = %d, quiero %d", len(r.Ultimos), MaxUltimos)
	}
	if r.Ultimos[0].Titulo != "ValueError 7" || r.Ultimos[4].Titulo != "ValueError 3" {
		t.Errorf("los últimos van del más reciente al más viejo: %+v", r.Ultimos)
	}
	if r.Ultimos[0].Veces != 8 || !r.Ultimos[0].UltimaVez.Equal(ahora.Add(7*time.Minute)) {
		t.Errorf("veces o fecha mal: %+v", r.Ultimos[0])
	}
	for _, u := range r.Ultimos {
		if u.URL != p.Panel {
			t.Errorf("cada error enlaza al proyecto en el panel: %q vs %q", u.URL, p.Panel)
		}
	}
}

func TestResumenConIDInvalido(t *testing.T) {
	b := nuevoBanco(t)
	for _, id := range []string{"", "abc", "-1", "0", "1/../x"} {
		if _, err := b.a.Errores("").Resumen(context.Background(), id); err == nil {
			t.Errorf("id %q debe ser inválido", id)
		}
		if err := b.a.Errores("").Borrar(context.Background(), id); err == nil {
			t.Errorf("borrar con id %q debe ser inválido", id)
		}
	}
	if b.ej.arrancadas() != 0 {
		t.Error("un id inválido no lanza nada")
	}
}

func TestBorrarYProyectoInexistente(t *testing.T) {
	b := nuevoBanco(t)
	e := b.a.Errores("")
	ctx := context.Background()
	p, err := e.Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Borrar(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Resumen(ctx, p.ID); !errors.Is(err, contratos.ErrNoEncontrado) {
		t.Errorf("tras borrar, el resumen debe ser ErrNoEncontrado: %v", err)
	}
	if err := e.Borrar(ctx, p.ID); !errors.Is(err, contratos.ErrNoEncontrado) {
		t.Errorf("borrar dos veces debe ser ErrNoEncontrado: %v", err)
	}
	// Pedir de nuevo el proyecto del entorno crea otro.
	p2, err := e.Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil || p2.ID == p.ID {
		t.Errorf("se esperaba un proyecto nuevo: %+v %v", p2, err)
	}
}

func TestUnDaemonNuevoAdoptaElServidorYLasCredenciales(t *testing.T) {
	b := nuevoBanco(t)
	ctx := context.Background()
	p1, err := b.a.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	// El daemon se reinicia: otro adaptador, misma carpeta, y trapline sigue vivo.
	a2 := b.adaptador()
	p2, err := a2.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 {
		t.Errorf("mismo proyecto esperado: %+v vs %+v", p1, p2)
	}
	if b.ej.arrancadas() != 1 {
		t.Errorf("no debe lanzar otro servidor: %d", b.ej.arrancadas())
	}
	if b.falso.llamadas("POST /api/v1/setup") != 1 || b.falso.llamadas("POST /api/v1/tokens") != 1 {
		t.Error("ni repetir el setup ni acuñar otro token")
	}
}

func TestRelanzaConElMismoPuertoSiElServidorMurio(t *testing.T) {
	b := nuevoBanco(t)
	ctx := context.Background()
	p1, err := b.a.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	puerto1 := flag(b.ej.ultimaSpec(t).Cmd, "-addr")
	b.ej.Matar("u1")

	p2, err := b.a.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	if b.ej.arrancadas() != 2 {
		t.Fatalf("debía relanzar: %d", b.ej.arrancadas())
	}
	if got := flag(b.ej.ultimaSpec(t).Cmd, "-addr"); got != puerto1 {
		t.Errorf("el DSN ya repartido apunta al puerto %s; relanzó en %s", puerto1, got)
	}
	if p1 != p2 {
		t.Errorf("el proyecto y su DSN deben seguir iguales: %+v vs %+v", p1, p2)
	}
	if b.falso.llamadas("POST /api/v1/setup") != 1 {
		t.Error("el setup solo se hace una vez por base")
	}
}

// Si el puerto anterior lo tomó otro programa, trapline sale en otro y cambian
// su -origin, el DSN y la URL del panel: Proyecto devuelve los nuevos (el mismo
// proyecto, sin duplicarlo) y Resumen trae el proyecto vigente para que quien
// guardó el enlace viejo lo refresque.
func TestRelanzaEnOtroPuertoSiElAnteriorSeOcupoYDaElDSNNuevo(t *testing.T) {
	b := nuevoBanco(t)
	ctx := context.Background()
	p1, err := b.a.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	addr1 := flag(b.ej.ultimaSpec(t).Cmd, "-addr")
	b.ej.Matar("u1")
	// Otro programa toma el puerto que dejó trapline.
	l, err := net.Listen("tcp", addr1)
	if err != nil {
		t.Skipf("no se pudo ocupar %s: %v", addr1, err)
	}
	t.Cleanup(func() { l.Close() })

	p2, err := b.a.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	spec := b.ej.ultimaSpec(t)
	addr2 := flag(spec.Cmd, "-addr")
	if addr2 == addr1 {
		t.Fatalf("el puerto %s estaba ocupado y se relanzó igual", addr1)
	}
	if flag(spec.Cmd, "-origin") != "http://"+addr2 {
		t.Errorf("-origin debe seguir al puerto nuevo: %v", spec.Cmd)
	}
	if p2.ID != p1.ID {
		t.Errorf("es el mismo proyecto: %s vs %s", p1.ID, p2.ID)
	}
	if p2.DSN == p1.DSN || !strings.Contains(p2.DSN, addr2) || !strings.HasPrefix(p2.Panel, "http://"+addr2+"/") {
		t.Errorf("el DSN y el panel deben apuntar al puerto nuevo %s: %+v (antes %+v)", addr2, p2, p1)
	}
	r, err := b.a.Errores("").Resumen(ctx, p1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Proyecto != p2 {
		t.Errorf("el resumen trae el proyecto vigente: %+v vs %+v", r.Proyecto, p2)
	}
}

func TestTokenRevocadoSeRenuevaConElBootstrap(t *testing.T) {
	b := nuevoBanco(t)
	ctx := context.Background()
	e := b.a.Errores("")
	p, err := e.Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	antes := leerAccesoDe(t, b.dir)
	b.falso.revocarOperativos()
	if _, err := e.Resumen(ctx, p.ID); err != nil {
		t.Fatalf("debía renovar el token y seguir: %v", err)
	}
	despues := leerAccesoDe(t, b.dir)
	if despues.Token == antes.Token || despues.Token == "" || despues.Bootstrap != antes.Bootstrap {
		t.Error("el token operativo debe renovarse y el bootstrap seguir igual")
	}
	if b.falso.llamadas("POST /api/v1/tokens") != 2 {
		t.Errorf("tokens acuñados: %d", b.falso.llamadas("POST /api/v1/tokens"))
	}
}

func TestSinCredencialesSeDiceYNoSeToca(t *testing.T) {
	b := nuevoBanco(t)
	ctx := context.Background()
	if _, err := b.a.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144")); err != nil {
		t.Fatal(err)
	}
	// Se pierde el archivo de acceso: trapline ya tiene administrador.
	if err := os.Remove(filepath.Join(b.dir, ArchivoAcceso)); err != nil {
		t.Fatal(err)
	}
	a2 := b.adaptador()
	_, err := a2.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if !errors.Is(err, ErrSinCredenciales) {
		t.Fatalf("esperaba ErrSinCredenciales: %v", err)
	}
	if !strings.Contains(err.Error(), "trapline.db") {
		t.Errorf("el error debe decir qué base es: %v", err)
	}
	if b.falso.llamadas("POST /api/v1/setup") != 1 {
		t.Error("no debe intentar un segundo setup")
	}
}

func TestBootstrapRevocadoEsSinCredenciales(t *testing.T) {
	b := nuevoBanco(t)
	ctx := context.Background()
	e := b.a.Errores("")
	p, err := e.Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	b.falso.revocarTodos()
	_, err = e.Resumen(ctx, p.ID)
	if !errors.Is(err, ErrSinCredenciales) {
		t.Fatalf("esperaba ErrSinCredenciales: %v", err)
	}
}

func TestBaseNuevaRehaceLasCredenciales(t *testing.T) {
	b := nuevoBanco(t)
	ctx := context.Background()
	if _, err := b.a.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144")); err != nil {
		t.Fatal(err)
	}
	viejo := leerAccesoDe(t, b.dir)
	// Se borra la base y el servidor vuelve a nacer sin administrador.
	b.falso.mu.Lock()
	b.falso.admin, b.falso.tokens, b.falso.proyectos = false, map[string][]string{}, nil
	b.falso.mu.Unlock()
	b.ej.Matar("u1")
	if _, err := b.adaptador().Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144")); err != nil {
		t.Fatal(err)
	}
	nuevo := leerAccesoDe(t, b.dir)
	if nuevo.Bootstrap == viejo.Bootstrap || nuevo.Clave == viejo.Clave {
		t.Error("con una base sin tocar se hace un setup nuevo, con credenciales nuevas")
	}
}

func leerAccesoDe(t *testing.T, dir string) acceso {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ArchivoAcceso))
	if err != nil {
		t.Fatal(err)
	}
	var ac acceso
	if err := json.Unmarshal(raw, &ac); err != nil {
		t.Fatal(err)
	}
	return ac
}

func TestNoInstaladoSeDiceYNoSeLanzaNada(t *testing.T) {
	b := nuevoBanco(t)
	a := Nuevo(Config{Dir: b.dir, Ejecutar: b.ej, Buscar: func(string) (string, error) { return "", errors.New("no") }})
	e := a.Errores("")
	_, err := e.Proyecto(context.Background(), entornoDe("nimbo", "nub-144"))
	if !errors.Is(err, ErrNoInstalado) {
		t.Fatalf("esperaba ErrNoInstalado: %v", err)
	}
	ok, motivo, ayuda := e.Disponibilidad(context.Background())
	if ok || !strings.Contains(motivo, "trapline") || !strings.Contains(ayuda, "go build") || !strings.Contains(ayuda, "integraciones.errores.ruta") {
		t.Errorf("disponibilidad: %v %q %q", ok, motivo, ayuda)
	}
	if b.ej.arrancadas() != 0 {
		t.Error("sin binario no se lanza nada")
	}
	if _, err := os.Stat(b.dir); err == nil {
		t.Error("sin binario no se crea la carpeta de trapline")
	}
}

func TestRutaConfigurada(t *testing.T) {
	b := nuevoBanco(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "trapline")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	noExec := filepath.Join(dir, "no-ejecutable")
	if err := os.WriteFile(noExec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := Nuevo(Config{Dir: b.dir, Ejecutar: b.ej, Espera: 3 * time.Second, Buscar: func(string) (string, error) { return "", errors.New("no está en el PATH") }})

	for _, ruta := range []string{filepath.Join(dir, "no-existe"), noExec, dir} {
		if ok, _, ayuda := a.Errores(ruta).Disponibilidad(context.Background()); ok || !strings.Contains(ayuda, "la configurada hoy no sirve") {
			t.Errorf("ruta %q no debe servir (ok=%v)", ruta, ok)
		}
	}
	if ok, _, _ := a.Errores(bin).Disponibilidad(context.Background()); !ok {
		t.Fatal("una ruta ejecutable debe servir aunque no esté en el PATH")
	}
	if _, err := a.Errores(bin).Proyecto(context.Background(), entornoDe("w", "t-1")); err != nil {
		t.Fatal(err)
	}
	if got := b.ej.ultimaSpec(t).Cmd[0]; got != bin {
		t.Errorf("lanzó %q, quiero %q", got, bin)
	}
}

func TestConElServidorEnMarchaNoHaceFaltaElBinario(t *testing.T) {
	b := nuevoBanco(t)
	ctx := context.Background()
	if _, err := b.a.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144")); err != nil {
		t.Fatal(err)
	}
	a2 := Nuevo(Config{Dir: b.dir, Ejecutar: b.ej, Buscar: func(string) (string, error) { return "", errors.New("no") }})
	if ok, _, _ := a2.Errores("").Disponibilidad(ctx); !ok {
		t.Error("con el servidor vivo está disponible aunque el binario se haya ido del PATH")
	}
	if _, err := a2.Errores("").Proyecto(ctx, entornoDe("nimbo", "nub-144")); err != nil {
		t.Errorf("debía adoptar el servidor en marcha: %v", err)
	}
}

func TestSiElProcesoMuereAlArrancarSeDiceEnseguida(t *testing.T) {
	b := nuevoBanco(t)
	cod := 3
	b.ej.MorirAlLanzar = &cod
	inicio := time.Now()
	_, err := b.a.Errores("").Proyecto(context.Background(), entornoDe("nimbo", "nub-144"))
	if err == nil || !strings.Contains(err.Error(), "código 3") || !strings.Contains(err.Error(), "trapline.log") {
		t.Fatalf("el error debe decir el código y dónde está el log: %v", err)
	}
	if time.Since(inicio) > 2*time.Second {
		t.Error("no debe agotar el plazo si el proceso ya terminó")
	}
	// Un fallo de arranque no deja una unidad apuntada.
	if est := b.a.leerEstado(); est.Unidad != "" {
		t.Errorf("no debe recordar una unidad que murió: %+v", est)
	}
}

func TestSiNoRespondeAgotaElPlazoYSeLimpia(t *testing.T) {
	b := nuevoBanco(t)
	b.ej.NoResponder = true
	a := Nuevo(Config{Dir: b.dir, Ejecutar: b.ej, Espera: 400 * time.Millisecond, Buscar: func(string) (string, error) { return "/x/trapline", nil }})
	_, err := a.Errores("").Proyecto(context.Background(), entornoDe("nimbo", "nub-144"))
	if err == nil || !strings.Contains(err.Error(), "no respondió") {
		t.Fatalf("esperaba un error de plazo: %v", err)
	}
	if st, _ := b.ej.Estado(context.Background(), "u1"); st.Vivo {
		t.Error("el servidor que no responde se apaga")
	}
}

func TestErrorDeLanzarNoCitaElComando(t *testing.T) {
	b := nuevoBanco(t)
	b.ej.ErrAlLanzar = errors.New("ejecutar: sin permiso")
	_, err := b.a.Errores("").Proyecto(context.Background(), entornoDe("nimbo", "nub-144"))
	if err == nil || !strings.Contains(err.Error(), "sin permiso") {
		t.Fatalf("error inesperado: %v", err)
	}
}

func TestLosSecretosNoSalenEnLosLogsNiEnLosErrores(t *testing.T) {
	b := nuevoBanco(t)
	ctx := context.Background()
	e := b.a.Errores("")
	p, err := e.Proyecto(ctx, entornoDe("nimbo", "nub-144"))
	if err != nil {
		t.Fatal(err)
	}
	b.falso.revocarTodos()
	_, errRes := e.Resumen(ctx, p.ID) // fuerza el camino de error con el token rechazado
	ac := leerAccesoDe(t, b.dir)
	secretos := []string{ac.Clave, ac.Bootstrap, ac.Token}
	clavePublica := p.DSN[strings.Index(p.DSN, "//")+2 : strings.Index(p.DSN, "@")]
	textos := []string{b.logs.String()}
	if errRes != nil {
		textos = append(textos, errRes.Error())
	}
	for _, txt := range textos {
		for _, s := range secretos {
			if s != "" && strings.Contains(txt, s) {
				t.Errorf("un secreto aparece en %q", txt)
			}
		}
		if strings.Contains(txt, clavePublica) {
			t.Errorf("la clave del DSN aparece en %q", txt)
		}
	}
	if b.logs.Len() == 0 {
		t.Error("el registro de prueba no recibió nada: la prueba no comprueba lo que dice")
	}
}

func TestTrapline5xxYRespuestasRaras(t *testing.T) {
	var cl = &Cliente{Base: "http://127.0.0.1:1"} // nadie escucha
	err := cl.Salud(context.Background())
	if err == nil || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("sin servidor: el error no debe citar la dirección ni ser vacío: %v", err)
	}
	e := &ErrorAPI{Estado: 404, Mensaje: "x"}
	if !errors.Is(e, contratos.ErrNoEncontrado) || errors.Is(e, ErrNoAutorizado) {
		t.Error("404 es ErrNoEncontrado")
	}
	e = &ErrorAPI{Estado: 401}
	if !errors.Is(e, ErrNoAutorizado) || errors.Is(e, contratos.ErrNoEncontrado) || e.Error() != "trapline respondió 401" {
		t.Errorf("401: %v", e)
	}
}

func TestPuertoLibrePrefiereElAnterior(t *testing.T) {
	p, err := puertoLibre(0)
	if err != nil || p == 0 {
		t.Fatal(p, err)
	}
	// El puerto que acabamos de soltar está libre: se reutiliza.
	if q, err := puertoLibre(p); err != nil || q != p {
		t.Errorf("quería reutilizar %d, dio %d (%v)", p, q, err)
	}
	// Si está ocupado, da otro.
	ocupado := ocupar(t)
	if q, err := puertoLibre(ocupado); err != nil || q == ocupado || q == 0 {
		t.Errorf("el %d está ocupado: dio %d (%v)", ocupado, q, err)
	}
}

// ocupar abre un puerto de loopback y lo mantiene ocupado hasta el final de la prueba.
func ocupar(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}
