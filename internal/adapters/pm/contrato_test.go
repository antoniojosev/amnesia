package pm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/pm/client"

	"github.com/antoniojosev/amnesia/internal/adapters/pm/pmfake"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	"github.com/antoniojosev/amnesia/internal/entorno/pmcliente"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

// Test de contrato: el mismo recorrido de Ejecutar, Puertos y Descubrir contra
// dos pm, el falso por HTTP (que habla el openapi de pm 0.2.1) y, si hay uno
// vivo en 127.0.0.1:9797 (o PM_DAEMON_URL) con PS y rutas, el real. El real
// lanza un `sleep` de verdad como run de pm y lo limpia al terminar.

type cola struct {
	cli  *client.Client
	real bool
	// fake solo existe con el falso.
	fake *pmfake.Servidor
}

func TestContratoFake(t *testing.T) {
	s := pmfake.Nuevo(t)
	contrato(t, cola{cli: s.Cliente(), fake: s})
}

func TestContratoPMReal(t *testing.T) {
	url := os.Getenv("PM_DAEMON_URL")
	if url == "" {
		url = "http://127.0.0.1:9797"
	}
	cli := pmcliente.Nuevo(url)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	v, err := cli.Version(ctx)
	if err != nil {
		t.Skipf("no hay un pm vivo y compatible en %s: se prueba solo contra el falso", url)
	}
	if !v.Systemd {
		t.Skip("el pm vivo no tiene systemd de usuario: no puede lanzar procesos")
	}
	if _, err := cli.PS(ctx); err != nil {
		t.Skipf("el pm vivo no ofrece /api/v1/ps (anterior a 0.2.1): %v", err)
	}
	if _, err := cli.Routes.List(ctx); err != nil {
		t.Skipf("el pm vivo no ofrece /api/v1/routes (anterior a 0.2.1): %v", err)
	}
	contrato(t, cola{cli: cli, real: true})
}

func contrato(t *testing.T, c cola) {
	t.Run("ejecutar", func(t *testing.T) { contratoEjecutar(t, c) })
	t.Run("puertos", func(t *testing.T) { contratoPuertos(t, c) })
	t.Run("descubrir", func(t *testing.T) { contratoDescubrir(t, c) })
}

// dueñoNuevo da un dueño único y registra su limpieza en pm.
func dueñoNuevo(t *testing.T, c cola) string {
	t.Helper()
	var r [3]byte
	_, _ = rand.Read(r[:])
	h := hex.EncodeToString(r[:])
	dueño := "amnesia/ct" + h + "/CT-" + h
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = c.cli.Owners.Delete(ctx, DueñoPM(dueño))
	})
	return dueño
}

func programa(t *testing.T, nombre string) string {
	t.Helper()
	p, err := exec.LookPath(nombre)
	if err != nil {
		t.Skipf("falta %s en el PATH", nombre)
	}
	return p
}

// espera repite cond hasta que se cumpla o se acabe el plazo (el pm real tarda un instante en listar).
func espera(t *testing.T, que string, cond func() bool) {
	t.Helper()
	fin := time.Now().Add(8 * time.Second)
	for !cond() {
		if time.Now().After(fin) {
			t.Fatalf("no se cumplió a tiempo: %s", que)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func contratoEjecutar(t *testing.T, c cola) {
	ctx := context.Background()
	dueño := dueñoNuevo(t, c)
	logs := t.TempDir()
	e := &Ejecutor{Cliente: c.cli, DirLogs: logs}

	u, err := e.Arrancar(ctx, contratos.Spec{
		Nombre: "servicio", Dir: t.TempDir(), Cmd: []string{programa(t, "sleep"), "60"},
		Dueño: dueño, Env: map[string]string{"AMNESIA_TEST": "1"},
	})
	if err != nil {
		t.Fatalf("Arrancar: %v", err)
	}
	if !EsUnidadPM(u.ID) || u.Log == "" {
		t.Fatalf("unidad inesperada: %+v", u)
	}
	espera(t, "la unidad viva", func() bool {
		st, err := e.Estado(ctx, u.ID)
		return err == nil && st.Vivo
	})

	// pm la lista con el dueño traducido y el nombre de la unidad.
	rows, err := c.cli.PS(ctx)
	if err != nil {
		t.Fatalf("PS: %v", err)
	}
	var fila *client.Row
	for i := range rows {
		if "pm:"+rows[i].Name == u.ID {
			fila = &rows[i]
		}
	}
	if fila == nil {
		t.Fatalf("pm no lista la unidad %s: %+v", u.ID, rows)
	}
	if !strings.EqualFold(fila.Owner, DueñoPM(dueño)) {
		t.Fatalf("dueño en pm %q, se esperaba %q", fila.Owner, DueñoPM(dueño))
	}

	// El log se abre (aunque aún esté vacío) y respeta el desplazamiento.
	rc, err := e.Logs(ctx, u.ID, 0)
	if err != nil {
		t.Fatalf("Logs: %v", err)
	}
	_, _ = io.ReadAll(rc)
	rc.Close()

	if err := e.Parar(ctx, u.ID); err != nil {
		t.Fatalf("Parar: %v", err)
	}
	espera(t, "la unidad parada", func() bool {
		st, err := e.Estado(ctx, u.ID)
		return err == nil && !st.Vivo
	})
	if err := e.Parar(ctx, u.ID); err != nil {
		t.Fatalf("Parar repetido debe ser idempotente: %v", err)
	}

	// PararDueño detiene lo del dueño y es idempotente.
	u2, err := e.Arrancar(ctx, contratos.Spec{Nombre: "otro", Dir: t.TempDir(), Cmd: []string{programa(t, "sleep"), "60"}, Dueño: dueño})
	if err != nil {
		t.Fatalf("Arrancar 2: %v", err)
	}
	if err := e.PararDueño(ctx, dueño); err != nil {
		t.Fatalf("PararDueño: %v", err)
	}
	espera(t, "u2 parada", func() bool {
		st, err := e.Estado(ctx, u2.ID)
		return err == nil && !st.Vivo
	})
	if err := e.PararDueño(ctx, dueño); err != nil {
		t.Fatalf("PararDueño repetido: %v", err)
	}
}

func contratoPuertos(t *testing.T, c cola) {
	ctx := context.Background()
	dueño := dueñoNuevo(t, c)
	owner := DueñoPM(dueño)
	slug := puertosentorno.SlugDe(dueño)
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Cliente: c.cli, Propio: propio}

	ps, err := p.Reservar(ctx, dueño, 2, 0)
	if err != nil || len(ps) != 2 || ps[0] == ps[1] {
		t.Fatalf("Reservar: %v %v", ps, err)
	}
	// pm tiene un arriendo por puerto a nombre del dueño.
	ls, err := c.cli.Leases.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	var enPM []int
	for _, l := range ls {
		enPM = append(enPM, l.Ports...)
	}
	slices.Sort(enPM)
	if want := slices.Sorted(slices.Values(ps)); !slices.Equal(enPM, want) {
		t.Fatalf("arriendos de pm %v, reservados %v", enPM, want)
	}

	// Publicar: el daemon enruta y pm tiene la ruta a nombre del dueño.
	host := slug + ".localhost"
	if err := p.Publicar(ctx, host, ps[0]); err != nil {
		t.Fatalf("Publicar: %v", err)
	}
	if d, ok := propio.Destino(slug); !ok || d != ps[0] {
		t.Fatalf("el proxy del daemon no enruta %s: %d %v", slug, d, ok)
	}
	rs, err := c.cli.Routes.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rs, func(r client.RouteInfo) bool {
		return r.Host == host && r.Port == ps[0] && strings.EqualFold(r.Owner, owner) && r.Source == client.RouteExplicit
	}) {
		t.Fatalf("pm no tiene la ruta %s → %d de %s: %+v", host, ps[0], owner, rs)
	}
	// Cambiar de puerto (409 en pm) reemplaza la ruta.
	if err := p.Publicar(ctx, host, ps[1]); err != nil {
		t.Fatalf("Publicar de nuevo: %v", err)
	}
	rs, _ = c.cli.Routes.List(ctx)
	if !slices.ContainsFunc(rs, func(r client.RouteInfo) bool { return r.Host == host && r.Port == ps[1] }) {
		t.Fatalf("la ruta no pasó al segundo puerto: %+v", rs)
	}
	// Un puerto que no es del entorno no se publica, ni en el daemon ni en pm.
	if err := p.Publicar(ctx, host, 1); !errors.Is(err, puertosentorno.ErrNoPertenece) {
		t.Fatalf("publicar un puerto ajeno debe rechazarse, no %v", err)
	}
	if err := p.Publicar(ctx, "pm.localhost", ps[0]); !errors.Is(err, puertosentorno.ErrNoPertenece) {
		t.Fatalf("un nombre de otro entorno debe rechazarse, no %v", err)
	}

	if err := p.Liberar(ctx, dueño); err != nil {
		t.Fatalf("Liberar: %v", err)
	}
	if ls, _ := c.cli.Leases.List(ctx, owner); len(ls) != 0 {
		t.Fatalf("quedaron arriendos en pm: %+v", ls)
	}
	rs, _ = c.cli.Routes.List(ctx)
	if slices.ContainsFunc(rs, func(r client.RouteInfo) bool { return r.Host == host }) {
		t.Fatalf("quedó la ruta en pm: %+v", rs)
	}
	if _, ok := propio.Destino(slug); ok {
		t.Fatal("el daemon sigue enrutando un entorno liberado")
	}
	if err := p.Liberar(ctx, dueño); err != nil {
		t.Fatalf("Liberar es idempotente: %v", err)
	}
}

func contratoDescubrir(t *testing.T, c cola) {
	ctx := context.Background()
	dueño := dueñoNuevo(t, c)
	wt := t.TempDir()
	e := &Ejecutor{Cliente: c.cli, DirLogs: t.TempDir()}
	u, err := e.Arrancar(ctx, contratos.Spec{Nombre: "app", Dir: wt, Cmd: []string{programa(t, "sleep"), "60"}, Dueño: dueño})
	if err != nil {
		t.Fatalf("Arrancar: %v", err)
	}
	defer e.Parar(ctx, u.ID)
	espera(t, "la unidad viva", func() bool { st, err := e.Estado(ctx, u.ID); return err == nil && st.Vivo })

	// Sin descubrimiento propio, pm atribuye a la tarjeta lo que es de su dueño.
	d := &Descubrir{Cliente: c.cli}
	ms, err := d.Miembros(ctx, contratos.Busqueda{Dueño: dueño})
	if err != nil {
		t.Fatalf("Miembros: %v", err)
	}
	if len(ms) != 1 || ms[0].Origen != domain.OrigenDueno || !strings.EqualFold(ms[0].Dueño, DueñoPM(dueño)) || ms[0].Unidad == "" {
		t.Fatalf("pm debía atribuir la unidad al dueño: %+v", ms)
	}
	// Otra tarjeta no la ve.
	ms, _ = d.Miembros(ctx, contratos.Busqueda{Dueño: "amnesia/otro/OT-1"})
	if len(ms) != 0 {
		t.Fatalf("otra tarjeta no debe ver la unidad: %+v", ms)
	}
	// Lo que el descubrimiento propio vio (mismo PID) se enriquece, no se duplica.
	rows, _ := c.cli.PS(ctx)
	var pid int
	for _, r := range rows {
		if "pm:"+r.Name == u.ID {
			pid = r.PID
		}
	}
	propio := &fakes.Descubrir{Resultado: []domain.Miembro{{Tipo: domain.MiembroProceso, PID: pid, Origen: domain.OrigenWorktree, Cwd: wt}}}
	d = &Descubrir{Cliente: c.cli, Propio: propio}
	ms, err = d.Miembros(ctx, contratos.Busqueda{Dueño: dueño, Worktrees: []string{wt}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].Origen != domain.OrigenWorktree || !strings.EqualFold(ms[0].Dueño, DueñoPM(dueño)) {
		t.Fatalf("el miembro propio debía enriquecerse con el dueño de pm: %+v", ms)
	}
}

// puertoLibre pide un puerto libre al sistema.
func puertoLibre(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skip("no se pudo abrir un puerto de loopback")
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
