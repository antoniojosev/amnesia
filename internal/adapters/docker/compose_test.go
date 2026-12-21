package docker

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// guionDocker escribe un «docker» de pega que registra sus argumentos (una
// línea por invocación) y contesta según variables de entorno. Devuelve la ruta
// del ejecutable y la del registro.
func guionDocker(t *testing.T) (bin, registro string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("el docker de pega es un script de shell")
	}
	dir := t.TempDir()
	registro = filepath.Join(dir, "llamadas.log")
	bin = filepath.Join(dir, "docker")
	script := `#!/bin/sh
echo "$*" >> "` + registro + `"
[ -n "$FALSO_VAR" ] && echo "env:FALSO_VAR=$FALSO_VAR" >> "` + registro + `"
case "$1" in
  version)
    if [ -n "$FALSO_SIN_DAEMON" ]; then
      echo "failed to connect to the docker API at unix:///var/run/docker.sock" >&2
      echo "segunda linea" >&2
      exit 1
    fi
    echo 27.0.1
    exit 0;;
esac
if [ "$1 $2" = "compose version" ]; then
  if [ -n "$FALSO_SIN_COMPOSE" ]; then echo "docker: 'compose' is not a docker command." >&2; exit 1; fi
  echo "${FALSO_COMPOSE:-v2.29.1}"
  exit 0
fi
[ -n "$FALSO_SALIDA" ] && printf '%s\n' "$FALSO_SALIDA"
[ -n "$FALSO_ERR" ] && echo "$FALSO_ERR" >&2
exit ${FALSO_SALIDA_CODIGO:-0}
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, registro
}

func llamadas(t *testing.T, registro string) []string {
	t.Helper()
	b, err := os.ReadFile(registro)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestDisponibleExplicaPorQueNo(t *testing.T) {
	ctx := context.Background()
	// Sin el comando.
	err := (&CLI{Bin: "docker-que-no-existe-amnesia"}).Disponible(ctx)
	if !errors.Is(err, ErrNoDisponible) || !strings.Contains(Motivo(err), "no se encontró el comando docker") {
		t.Fatalf("sin comando: %v", err)
	}
	bin, _ := guionDocker(t)
	c := &CLI{Bin: bin}
	if err := c.Disponible(ctx); err != nil {
		t.Fatalf("con todo: %v", err)
	}

	// El daemon no responde: el motivo trae la primera línea del error, acotada.
	t.Setenv("FALSO_SIN_DAEMON", "1")
	err = c.Disponible(ctx)
	if !errors.Is(err, ErrNoDisponible) || !strings.HasPrefix(Motivo(err), "el daemon de Docker no responde: failed to connect") || strings.Contains(Motivo(err), "segunda") {
		t.Fatalf("sin daemon: %v", err)
	}
	// ComposeDisponible no habla con el daemon.
	if err := c.ComposeDisponible(ctx); err != nil {
		t.Errorf("ComposeDisponible no debe pedir el daemon: %v", err)
	}
	t.Setenv("FALSO_SIN_DAEMON", "")

	// Sin el plugin compose.
	t.Setenv("FALSO_SIN_COMPOSE", "1")
	if err := c.Disponible(ctx); !errors.Is(err, ErrNoDisponible) || !strings.Contains(Motivo(err), "docker compose no está instalado") {
		t.Fatalf("sin compose: %v", err)
	}
	t.Setenv("FALSO_SIN_COMPOSE", "")

	// Compose viejo: no entiende !override.
	t.Setenv("FALSO_COMPOSE", "v2.20.3")
	err = c.Disponible(ctx)
	if !errors.Is(err, ErrNoDisponible) || !strings.Contains(Motivo(err), "2.20") || !strings.Contains(Motivo(err), "2.24") {
		t.Fatalf("compose viejo: %v", err)
	}
	for _, v := range []string{"v2.24.0", "2.29.1-desktop.1", "5.0.2", "dev"} {
		t.Setenv("FALSO_COMPOSE", v)
		if err := c.Disponible(ctx); err != nil {
			t.Errorf("compose %s debería servir: %v", v, err)
		}
	}
}

func TestVersionCompose(t *testing.T) {
	for entrada, want := range map[string][2]int{"v2.29.1": {2, 29}, "2.24.0-desktop.1\n": {2, 24}, "5.0.2": {5, 0}} {
		ma, me, ok := versionCompose(entrada)
		if !ok || ma != want[0] || me != want[1] {
			t.Errorf("%q: %d.%d %v", entrada, ma, me, ok)
		}
	}
	if _, _, ok := versionCompose("dev"); ok {
		t.Error("una versión de desarrollo no se reconoce")
	}
}

func TestVerbosArmanLosArgumentosEsperados(t *testing.T) {
	bin, reg := guionDocker(t)
	c := &CLI{Bin: bin}
	ctx := context.Background()
	o := Orden{Dir: t.TempDir(), Proyecto: "amnesia-nimbo-nub-1", Archivos: []string{"/r/compose.yaml", "/e/compose.override.yaml"}}

	if err := c.Up(ctx, o, []string{"app", "db"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Up(ctx, o, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Down(ctx, o, false); err != nil {
		t.Fatal(err)
	}
	if err := c.Down(ctx, o, true); err != nil {
		t.Fatal(err)
	}
	if err := c.Exec(ctx, o, "app", []string{"npm", "run", "x y"}); err != nil {
		t.Fatal(err)
	}
	pre := "compose -p amnesia-nimbo-nub-1 -f /r/compose.yaml -f /e/compose.override.yaml --progress plain "
	want := []string{
		pre + "up -d app db",
		pre + "up -d",
		pre + "down",
		pre + "down --volumes",
		pre + "exec -T app npm run x y",
	}
	got := llamadas(t, reg)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("llamadas:\n%s\nquería:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Sin archivos solo se identifica el proyecto (basta para bajarlo).
	sin := Orden{Proyecto: "amnesia-nimbo-nub-1"}
	if err := c.Down(ctx, sin, false); err != nil {
		t.Fatal(err)
	}
	got = llamadas(t, reg)
	if last := got[len(got)-1]; last != "compose -p amnesia-nimbo-nub-1 --progress plain down" {
		t.Errorf("down sin archivos: %q", last)
	}
}

func TestExecPasaLasVariablesPorNombreYNoPorValor(t *testing.T) {
	bin, reg := guionDocker(t)
	c := &CLI{Bin: bin}
	o := Orden{Proyecto: "p", Env: []string{"FALSO_VAR=valor-secreto-123", "OTRA=x", "con espacio=y", "=z"}}
	if err := c.Exec(context.Background(), o, "app", []string{"npm", "run", "setup"}); err != nil {
		t.Fatal(err)
	}
	l := strings.Join(llamadas(t, reg), "\n")
	primera := strings.Split(l, "\n")[0]
	if want := "exec -T -e FALSO_VAR -e OTRA app npm run setup"; !strings.HasSuffix(primera, want) {
		t.Errorf("exec:\n%q\nquería que terminara en %q", primera, want)
	}
	if strings.Contains(primera, "valor-secreto-123") {
		t.Errorf("el valor de la variable no va en los argumentos: %q", primera)
	}
	if !strings.Contains(l, "env:FALSO_VAR=valor-secreto-123") {
		t.Errorf("el valor debe llegar por el entorno del proceso: %q", l)
	}
}

func TestLosVerbosRechazanLoQueNoTieneLaForma(t *testing.T) {
	bin, reg := guionDocker(t)
	c := &CLI{Bin: bin}
	ctx := context.Background()
	ok := Orden{Proyecto: "amnesia-x-y", Archivos: []string{"/a.yaml"}}
	casos := map[string]func() error{
		"proyecto con mayúsculas":  func() error { return c.Up(ctx, Orden{Proyecto: "Amnesia"}, nil) },
		"proyecto como opción":     func() error { return c.Up(ctx, Orden{Proyecto: "--help"}, nil) },
		"proyecto vacío":           func() error { return c.Down(ctx, Orden{}, false) },
		"archivo relativo":         func() error { return c.Up(ctx, Orden{Proyecto: "p", Archivos: []string{"compose.yaml"}}, nil) },
		"servicio como opción":     func() error { return c.Up(ctx, ok, []string{"--build"}) },
		"servicio con espacio":     func() error { return c.Up(ctx, ok, []string{"a b"}) },
		"exec con servicio malo":   func() error { return c.Exec(ctx, ok, "-T", []string{"ls"}) },
		"exec con opción de más":   func() error { return c.Exec(ctx, ok, "app", []string{"--privileged"}) },
		"exec sin comando":         func() error { return c.Exec(ctx, ok, "app", nil) },
		"carpeta que no existe":    func() error { return c.Up(ctx, Orden{Dir: "/no/existe/amnesia", Proyecto: "p"}, nil) },
		"ps con proyecto inválido": func() error { _, err := c.PS(ctx, Orden{Proyecto: "x y"}); return err },
	}
	for nombre, f := range casos {
		if err := f(); err == nil {
			t.Errorf("%s: debe rechazarse", nombre)
		}
	}
	if l := llamadas(t, reg); len(l) != 0 {
		t.Errorf("no debió ejecutarse nada: %v", l)
	}
}

func TestSalidaVaAlWriterYElErrorNoLaCita(t *testing.T) {
	bin, reg := guionDocker(t)
	c := &CLI{Bin: bin}
	t.Setenv("FALSO_ERR", "error con valor-secreto-123")
	t.Setenv("FALSO_SALIDA_CODIGO", "3")
	var sal bytes.Buffer
	o := Orden{Proyecto: "p", Salida: &sal, Env: []string{"FALSO_VAR=valor-secreto-123"}}
	err := c.Up(context.Background(), o, nil)
	if err == nil || !strings.Contains(err.Error(), "código 3") {
		t.Fatalf("quería el código de salida: %v", err)
	}
	if strings.Contains(err.Error(), "valor-secreto-123") {
		t.Errorf("el error cita la salida: %v", err)
	}
	if !strings.Contains(sal.String(), "valor-secreto-123") {
		t.Errorf("la salida va al writer: %q", sal.String())
	}
	// Env llega al proceso de docker, y no a su línea de comandos.
	l := strings.Join(llamadas(t, reg), "\n")
	if !strings.Contains(l, "env:FALSO_VAR=valor-secreto-123") {
		t.Errorf("Env no llegó al proceso: %q", l)
	}
	if strings.Contains(strings.Split(l, "\n")[0], "valor-secreto-123") {
		t.Errorf("Env no va en la línea de comandos: %q", l)
	}
}

func TestUpCancelableYSinSalida(t *testing.T) {
	bin, _ := guionDocker(t)
	c := &CLI{Bin: bin}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Up(ctx, Orden{Proyecto: "p"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("con el contexto cancelado: %v", err)
	}
	// Salida nil no rompe.
	if err := c.Down(context.Background(), Orden{Proyecto: "p"}, false); err != nil {
		t.Fatal(err)
	}
}

func TestPSLeeListaYUnObjetoPorLinea(t *testing.T) {
	fila := `{"Name":"p-web-1","Service":"web","State":"running","Health":"healthy","ExitCode":0,"Publishers":[{"URL":"127.0.0.1","TargetPort":8000,"PublishedPort":20001,"Protocol":"tcp"},{"URL":"","TargetPort":9000,"PublishedPort":0,"Protocol":"tcp"}]}`
	otra := `{"Name":"p-job-1","Service":"job","State":"exited","ExitCode":3,"Publishers":null}`
	for nombre, salida := range map[string]string{
		"lista":  "[" + fila + "," + otra + "]",
		"lineas": fila + "\n" + otra,
	} {
		bin, reg := guionDocker(t)
		t.Setenv("FALSO_SALIDA", salida)
		got, err := (&CLI{Bin: bin}).PS(context.Background(), Orden{Proyecto: "p"})
		if err != nil || len(got) != 2 {
			t.Fatalf("%s: %v %+v", nombre, err, got)
		}
		w := got[0]
		if w.Servicio != "web" || w.Contenedor != "p-web-1" || w.Estado != "running" || w.Salud != "healthy" ||
			len(w.Puertos) != 1 || w.Puertos[0] != (PuertoPublicado{Host: 20001, Interno: 8000, Protocolo: "tcp"}) {
			t.Errorf("%s: %+v", nombre, w)
		}
		if j := got[1]; j.Estado != "exited" || j.Salida != 3 || len(j.Puertos) != 0 {
			t.Errorf("%s: %+v", nombre, j)
		}
		if l := llamadas(t, reg); !strings.HasSuffix(l[0], "ps -a --format json") {
			t.Errorf("%s: %v", nombre, l)
		}
	}
	if got, err := parsearPS(nil); err != nil || got != nil {
		t.Errorf("vacío: %v %v", got, err)
	}
	if _, err := parsearPS([]byte("no es json")); err == nil {
		t.Error("una respuesta inválida es un error")
	}
}

func TestLogsPideDesdeYTope(t *testing.T) {
	bin, reg := guionDocker(t)
	t.Setenv("FALSO_SALIDA", "web-1  | hola")
	desde := time.Date(2026, 10, 12, 9, 30, 0, 0, time.FixedZone("x", 3600))
	txt, err := (&CLI{Bin: bin}).Logs(context.Background(), Orden{Proyecto: "p"}, desde, 200)
	if err != nil || !strings.Contains(txt, "hola") {
		t.Fatalf("%q %v", txt, err)
	}
	if l := llamadas(t, reg)[0]; !strings.HasSuffix(l, "logs --no-color --tail 200 --since 2026-10-12T08:30:00Z") {
		t.Errorf("args: %q", l)
	}
}

func TestSinDockerEsErrNoDisponible(t *testing.T) {
	err := error(&SinDocker{Motivo: "porque sí"})
	if !errors.Is(err, ErrNoDisponible) || Motivo(err) != "porque sí" || !strings.Contains(err.Error(), "porque sí") {
		t.Fatal(err)
	}
	if Motivo(errors.New("otro")) != "" {
		t.Error("un error cualquiera no tiene motivo")
	}
}

func TestProyectosAmnesiaListaSoloLosEtiquetadosYSinRepetir(t *testing.T) {
	bin, reg := guionDocker(t)
	t.Setenv("FALSO_SALIDA", strings.Join([]string{
		"amnesia-nimbo-nub-1|nimbo|NUB-1",
		"amnesia-nimbo-nub-1|nimbo|NUB-1", // otro servicio del mismo proyecto
		"amnesia-nimbo-nub-2|nimbo|NUB-2",
		"|nimbo|NUB-3",                  // sin proyecto de Compose
		"Raro Nombre|nimbo|NUB-4",       // un nombre que no se podría bajar
		"amnesia-x-y|x",                 // línea malformada
		"amnesia-yo-yo-1|yo|YO-1|extra", // sobran campos
	}, "\n"))
	ps, err := (&CLI{Bin: bin}).ProyectosAmnesia(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0] != (ProyectoAmnesia{Nombre: "amnesia-nimbo-nub-1", Workspace: "nimbo", Tarjeta: "NUB-1"}) || ps[1].Nombre != "amnesia-nimbo-nub-2" {
		t.Fatalf("proyectos: %+v", ps)
	}
	ll := llamadas(t, reg)
	if len(ll) != 1 || !strings.HasPrefix(ll[0], "ps -a --filter label=amnesia.tarjeta --format ") {
		t.Fatalf("llamadas: %q", ll)
	}
}

func TestProyectosAmnesiaSinDockerEsError(t *testing.T) {
	if _, err := (&CLI{Bin: "docker-que-no-existe-amnesia"}).ProyectosAmnesia(context.Background()); err == nil {
		t.Fatal("sin docker debe fallar")
	}
}
