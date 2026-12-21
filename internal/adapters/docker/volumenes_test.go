package docker

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// dockerDeVolumenes escribe un «docker» de pega que contesta a cada verbo de
// los volúmenes y registra sus argumentos (una línea por invocación). El
// contenido que recibe `run` por la entrada estándar queda en <dir>/stdin.
func dockerDeVolumenes(t *testing.T) (bin, registro, stdin string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("el docker de pega es un script de shell")
	}
	dir := t.TempDir()
	registro = filepath.Join(dir, "llamadas.log")
	stdin = filepath.Join(dir, "stdin")
	bin = filepath.Join(dir, "docker")
	script := `#!/bin/sh
echo "$*" >> "` + registro + `"
case "$1 $2" in
  "volume ls")
    printf 'amnesia-ws-nub-1_pgdata|local\namnesia-ws-nub-1_nube|nfs\n'
    ;;
  "volume inspect")
    if [ "$FALSO_SIN_VOLUMEN" = "1" ]; then
      echo "Error response from daemon: get $5: no such volume: $5" >&2
      exit 1
    fi
    ;;
  "ps -a")
    printf '0123456789abcdef0123\nfedcba9876543210fedc\n'
    ;;
  "ps --filter")
    printf 'amnesia-ws-nub-1-db-1\n\namnesia-ws-nub-1-web-1\n'
    ;;
  "inspect --format")
    printf 'db|[{"Type":"volume","Name":"amnesia-ws-nub-1_pgdata","Source":"/var/lib/docker/volumes/x/_data","Destination":"/var/lib/postgresql/data"},{"Type":"volume","Name":"compartido","Destination":"/shared"}]\n'
    printf 'web|[{"Type":"bind","Source":"/work/storage","Destination":"/app/storage"},{"Type":"volume","Name":"amnesia-ws-nub-1_pgdata","Destination":"/x"},{"Type":"tmpfs","Destination":"/tmp"}]\n'
    printf 'sin|null\n'
    ;;
  "run --rm")
    case "$*" in
      *" -i "*)
        if [ -n "$FALSO_ESPERA" ]; then sleep 1; fi
        cat > "` + stdin + `" ;;
      *)
        if [ -n "$FALSO_BLOQUEA" ]; then exec sleep 30; fi
        if [ -n "$FALSO_MUCHO" ]; then head -c 300000 /dev/zero; fi
        printf 'CONTENIDO-TAR' ;;
    esac
    if [ -n "$FALSO_ERR" ]; then echo "$FALSO_ERR" >&2; exit 125; fi
    ;;
esac
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, registro, stdin
}

// sinNombre cambia el nombre aleatorio del contenedor de copia por NOMBRE y
// comprueba que es uno de los propios de amnesia.
func sinNombre(t *testing.T, linea string) string {
	t.Helper()
	re := regexp.MustCompile(`--name (amnesia-copia-[0-9a-f]{16}) `)
	if !re.MatchString(linea) {
		t.Fatalf("el contenedor de copia lleva nombre propio: %s", linea)
	}
	return re.ReplaceAllString(linea, "--name NOMBRE ")
}

func TestMontajesDeUnProyecto(t *testing.T) {
	bin, registro, _ := dockerDeVolumenes(t)
	c := &CLI{Bin: bin}
	m, err := c.Montajes(context.Background(), "amnesia-ws-nub-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Volumenes) != 2 || m.Volumenes[0].Nombre != "amnesia-ws-nub-1_pgdata" || m.Volumenes[0].Driver != "local" ||
		m.Volumenes[1].Nombre != "amnesia-ws-nub-1_nube" || m.Volumenes[1].Driver != "nfs" {
		t.Fatalf("volúmenes: %+v", m.Volumenes)
	}
	if got := m.Volumenes[0].Servicios; len(got) != 2 || got[0] != "db" || got[1] != "web" {
		t.Errorf("servicios que lo montan: %v", got)
	}
	if len(m.Ajenos) != 2 {
		t.Fatalf("ajenos: %+v", m.Ajenos)
	}
	if a := m.Ajenos[0]; a.Tipo != "volume" || a.Origen != "compartido" || a.Servicio != "db" {
		t.Errorf("ajeno 0: %+v", a)
	}
	if a := m.Ajenos[1]; a.Tipo != "bind" || a.Origen != "/work/storage" || a.Servicio != "web" || a.Destino != "/app/storage" {
		t.Errorf("ajeno 1: %+v", a)
	}
	ls := llamadas(t, registro)
	if len(ls) != 3 {
		t.Fatalf("llamadas: %v", ls)
	}
	if !strings.Contains(ls[0], "--filter label=com.docker.compose.project=amnesia-ws-nub-1") ||
		!strings.Contains(ls[1], "--filter label=com.docker.compose.project=amnesia-ws-nub-1") {
		t.Errorf("filtran por el proyecto: %v", ls)
	}
	// Solo se piden servicio y montajes: nunca el inspect completo (trae el entorno).
	if !strings.HasPrefix(ls[2], "inspect --format ") || strings.Contains(ls[2], ".Config.Env") {
		t.Errorf("inspect: %s", ls[2])
	}
}

func TestMontajesProyectoInvalido(t *testing.T) {
	bin, registro, _ := dockerDeVolumenes(t)
	c := &CLI{Bin: bin}
	for _, p := range []string{"", "-p", "Amnesia", "a b", "x;rm -rf /", "../x"} {
		if _, err := c.Montajes(context.Background(), p); err == nil {
			t.Errorf("%q: debía rechazarse", p)
		}
	}
	if ls := llamadas(t, registro); len(ls) != 0 {
		t.Errorf("no debió ejecutar nada: %v", ls)
	}
}

func TestGuardarVolumenArgumentosFijos(t *testing.T) {
	bin, registro, _ := dockerDeVolumenes(t)
	c := &CLI{Bin: bin}
	var b bytes.Buffer
	if err := c.GuardarVolumen(context.Background(), "amnesia-ws-nub-1_pgdata", &b); err != nil {
		t.Fatal(err)
	}
	if b.String() != "CONTENIDO-TAR" {
		t.Errorf("la salida de tar va al escritor: %q", b.String())
	}
	ls := llamadas(t, registro)
	if len(ls) != 2 || !strings.HasPrefix(ls[0], "volume inspect") {
		t.Fatalf("antes de copiar se comprueba que el volumen existe: %v", ls)
	}
	want := "run --rm --name NOMBRE --log-driver none --network none --security-opt no-new-privileges -v amnesia-ws-nub-1_pgdata:/datos:ro " + ImagenCopia + " tar -C /datos --numeric-owner -cf - ."
	if got := sinNombre(t, ls[1]); got != want {
		t.Errorf("run:\n got %s\nwant %s", ls[1], want)
	}
}

func TestRestaurarVolumenArgumentosFijos(t *testing.T) {
	bin, registro, stdin := dockerDeVolumenes(t)
	c := &CLI{Bin: bin, Imagen: "registro.local/alpine:3.21"}
	if err := c.RestaurarVolumen(context.Background(), "mi_volumen", strings.NewReader("TAR-A-RESTAURAR")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(stdin)
	if string(b) != "TAR-A-RESTAURAR" {
		t.Errorf("el tar llega por la entrada estándar: %q", b)
	}
	ls := llamadas(t, registro)
	want := "run --rm --name NOMBRE --log-driver none -i --network none --security-opt no-new-privileges -v mi_volumen:/datos registro.local/alpine:3.21 sh -c " + scriptRestaurar
	if len(ls) != 2 || sinNombre(t, ls[1]) != want {
		t.Errorf("run: %v", ls)
	}
	// El script es fijo: vacía lo oculto también y extrae.
	if !strings.Contains(scriptRestaurar, "-mindepth 1 -delete") || strings.Contains(scriptRestaurar, "$") {
		t.Errorf("script: %s", scriptRestaurar)
	}
}

func TestImagenInvalidaVuelveALaPorDefecto(t *testing.T) {
	for _, im := range []string{"", "-v /:/x", "alpine; rm -rf /", "Alp ine"} {
		if got := (&CLI{Imagen: im}).imagenCopia(); got != ImagenCopia {
			t.Errorf("%q → %q", im, got)
		}
	}
}

func TestVolumenInvalidoNoEjecutaNada(t *testing.T) {
	bin, registro, _ := dockerDeVolumenes(t)
	c := &CLI{Bin: bin}
	for _, v := range []string{"", "-v", "/etc", "../x", ".oculto", "a:b", "a b", "a/b", strings.Repeat("x", 300)} {
		if err := c.GuardarVolumen(context.Background(), v, &bytes.Buffer{}); err == nil {
			t.Errorf("guardar %q: debía rechazarse", v)
		}
		if err := c.RestaurarVolumen(context.Background(), v, strings.NewReader("")); err == nil {
			t.Errorf("restaurar %q: debía rechazarse", v)
		}
		if _, err := c.EnUso(context.Background(), v); err == nil {
			t.Errorf("en uso %q: debía rechazarse", v)
		}
	}
	if ls := llamadas(t, registro); len(ls) != 0 {
		t.Errorf("no debió ejecutar nada: %v", ls)
	}
}

func TestVolumenQueNoExisteNoSeCrea(t *testing.T) {
	bin, registro, _ := dockerDeVolumenes(t)
	t.Setenv("FALSO_SIN_VOLUMEN", "1")
	c := &CLI{Bin: bin}
	if err := c.GuardarVolumen(context.Background(), "fantasma", &bytes.Buffer{}); !errors.Is(err, ErrVolumenNoExiste) {
		t.Errorf("guardar: %v", err)
	}
	if err := c.RestaurarVolumen(context.Background(), "fantasma", strings.NewReader("x")); !errors.Is(err, ErrVolumenNoExiste) {
		t.Errorf("restaurar: %v", err)
	}
	for _, l := range llamadas(t, registro) {
		if strings.HasPrefix(l, "run") {
			t.Errorf("`docker run -v` habría creado el volumen vacío: %s", l)
		}
	}
}

func TestFalloDeCopiaExplicaSinArgumentos(t *testing.T) {
	bin, _, _ := dockerDeVolumenes(t)
	t.Setenv("FALSO_ERR", "Unable to find image 'alpine:3.20' locally\nsegunda línea")
	c := &CLI{Bin: bin}
	err := c.GuardarVolumen(context.Background(), "mi_volumen", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "Unable to find image") || strings.Contains(err.Error(), "segunda") || strings.Contains(err.Error(), "mi_volumen") {
		t.Errorf("el error cita la primera línea de stderr y no los argumentos: %v", err)
	}
}

// Si se cancela mientras se guarda, el contenedor de copia no queda huérfano:
// se quita con `docker rm -f` por su nombre.
func TestGuardarCanceladoQuitaElContenedor(t *testing.T) {
	bin, registro, _ := dockerDeVolumenes(t)
	t.Setenv("FALSO_BLOQUEA", "1")
	c := &CLI{Bin: bin}
	ctx, cancelar := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancelar() }()
	err := c.GuardarVolumen(ctx, "mi_volumen", &bytes.Buffer{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelado: %v", err)
	}
	ls := llamadas(t, registro)
	var nombre string
	for _, l := range ls {
		if strings.HasPrefix(l, "run ") {
			nombre = regexp.MustCompile(`--name (\S+)`).FindStringSubmatch(l)[1]
		}
	}
	if nombre == "" || ls[len(ls)-1] != "rm -f "+nombre {
		t.Errorf("tras cancelar se quita el contenedor %q: %v", nombre, ls)
	}
}

// escritorQueFalla acepta n bytes y después devuelve un error, como el que
// recibe la copia cuando no cabe en el tope o el disco se llena.
type escritorQueFalla struct{ n int }

func (e *escritorQueFalla) Write(p []byte) (int, error) {
	if len(p) > e.n {
		k := e.n
		e.n = 0
		return k, errors.New("sin espacio")
	}
	e.n -= len(p)
	return len(p), nil
}

// Si quien recibe la salida falla con el contexto aún vivo (tope de la copia,
// disco lleno), el CLI de docker muere por la tubería rota pero el contenedor
// sigue leyendo el volumen: también ahí se quita con `docker rm -f`.
func TestGuardarQueFallaElEscritorQuitaElContenedor(t *testing.T) {
	bin, registro, _ := dockerDeVolumenes(t)
	t.Setenv("FALSO_MUCHO", "1")
	c := &CLI{Bin: bin}
	err := c.GuardarVolumen(context.Background(), "mi_volumen", &escritorQueFalla{n: 1000})
	if err == nil {
		t.Fatal("debió fallar el escritor")
	}
	ls := llamadas(t, registro)
	var nombre string
	for _, l := range ls {
		if strings.HasPrefix(l, "run ") {
			nombre = regexp.MustCompile(`--name (\S+)`).FindStringSubmatch(l)[1]
		}
	}
	if nombre == "" || ls[len(ls)-1] != "rm -f "+nombre {
		t.Errorf("tras fallar el escritor se quita el contenedor %q: %v", nombre, ls)
	}
}

// Restaurar vacía el volumen antes de extraer: que el cliente se desconecte no
// debe matar el contenedor a medias.
func TestRestaurarNoSeCortaConLaPeticion(t *testing.T) {
	bin, registro, stdin := dockerDeVolumenes(t)
	t.Setenv("FALSO_ESPERA", "1")
	c := &CLI{Bin: bin}
	ctx, cancelar := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancelar() }()
	if err := c.RestaurarVolumen(ctx, "mi_volumen", strings.NewReader("TAR-ENTERO")); err != nil {
		t.Fatalf("restaurar con el contexto cancelado a medias: %v", err)
	}
	if b, _ := os.ReadFile(stdin); string(b) != "TAR-ENTERO" {
		t.Errorf("el tar llegó entero: %q", b)
	}
	for _, l := range llamadas(t, registro) {
		if strings.HasPrefix(l, "rm ") {
			t.Errorf("no había nada que quitar: %s", l)
		}
	}
}

func TestEnUsoDeUnVolumen(t *testing.T) {
	bin, registro, _ := dockerDeVolumenes(t)
	c := &CLI{Bin: bin}
	got, err := c.EnUso(context.Background(), "amnesia-ws-nub-1_pgdata")
	if err != nil || len(got) != 2 || got[0] != "amnesia-ws-nub-1-db-1" || got[1] != "amnesia-ws-nub-1-web-1" {
		t.Fatalf("%v %v", got, err)
	}
	if ls := llamadas(t, registro); len(ls) != 1 || ls[0] != "ps --filter volume=amnesia-ws-nub-1_pgdata --format {{.Names}}" {
		t.Errorf("llamadas: %v", ls)
	}
}

// TestVolumenesDockerReal prueba el ciclo completo contra un Docker de verdad:
// solo si se pide con AMNESIA_TEST_DOCKER=1, porque baja alpine y crea (y borra)
// un volumen de usar y tirar.
func TestVolumenesDockerReal(t *testing.T) {
	if os.Getenv("AMNESIA_TEST_DOCKER") != "1" {
		t.Skip("define AMNESIA_TEST_DOCKER=1 para probar contra un Docker real")
	}
	ctx := context.Background()
	c := &CLI{}
	if err := c.Disponible(ctx); err != nil {
		t.Skipf("sin Docker: %v", err)
	}
	proyecto := "amnesia-prueba-" + strings.ToLower(strings.ReplaceAll(t.TempDir()[len(os.TempDir())+1:], "/", "-"))
	if len(proyecto) > 60 {
		proyecto = proyecto[:60]
	}
	vol := proyecto + "_datos"
	docker := func(args ...string) string {
		t.Helper()
		out, err := c.salidaDocker(ctx, args[0], args...)
		if err != nil {
			t.Fatalf("docker %v: %v", args, err)
		}
		return out
	}
	docker("volume", "create", "--label", "com.docker.compose.project="+proyecto, vol)
	t.Cleanup(func() { _, _ = c.salidaDocker(ctx, "volume rm", "volume", "rm", "-f", vol) })
	escribir := func(script string) {
		docker("run", "--rm", "-v", vol+":/datos", c.imagenCopia(), "sh", "-c", script)
	}
	leer := func() string {
		return docker("run", "--rm", "-v", vol+":/datos:ro", c.imagenCopia(), "sh", "-c", "cd /datos && find . -mindepth 1 | sort | while read f; do if [ -f \"$f\" ]; then echo \"$f=$(cat \"$f\")\"; else echo \"$f\"; fi; done")
	}
	escribir("mkdir -p /datos/sub && echo uno > /datos/a.txt && echo dos > /datos/sub/b.txt && echo oculto > /datos/.oculto && chown 70:70 /datos/a.txt")
	original := leer()

	m, err := c.Montajes(ctx, proyecto)
	if err != nil || len(m.Volumenes) != 1 || m.Volumenes[0].Nombre != vol || m.Volumenes[0].Driver != "local" {
		t.Fatalf("montajes: %+v %v", m, err)
	}
	var tarball bytes.Buffer
	if err := c.GuardarVolumen(ctx, vol, &tarball); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		escribir("rm -rf /datos/* /datos/.oculto && echo roto > /datos/basura.txt")
		if leer() == original {
			t.Fatal("romper no cambió nada")
		}
		if err := c.RestaurarVolumen(ctx, vol, bytes.NewReader(tarball.Bytes())); err != nil {
			t.Fatal(err)
		}
		if got := leer(); got != original {
			t.Fatalf("vuelta %d: tras volver\n%s\nquería\n%s", i, got, original)
		}
	}
	// El dueño numérico sobrevive (--numeric-owner), no depende de /etc/passwd de alpine.
	if out := docker("run", "--rm", "-v", vol+":/datos:ro", c.imagenCopia(), "stat", "-c", "%u", "/datos/a.txt"); strings.TrimSpace(out) != "70" {
		t.Errorf("dueño de a.txt: %q", out)
	}
	if err := c.GuardarVolumen(ctx, vol+"-no-existe", &bytes.Buffer{}); !errors.Is(err, ErrVolumenNoExiste) {
		t.Errorf("volumen inexistente: %v", err)
	}
	if usan, err := c.EnUso(ctx, vol); err != nil || len(usan) != 0 {
		t.Errorf("en uso: %v %v", usan, err)
	}
}
