package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// dockerDeCorreo escribe un «docker» de pega que imita lo que el atrapa-correos
// usa: `run` crea el contenedor (si FALSO_ERR_RUN está puesto, falla), `inspect`
// lo describe o dice que no existe, `rm` lo quita y `ps` lista. Cada invocación
// queda en el registro, una línea por llamada.
func dockerDeCorreo(t *testing.T) (bin, registro string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("el docker de pega es un script de shell")
	}
	dir := t.TempDir()
	registro = filepath.Join(dir, "llamadas.log")
	existe := filepath.Join(dir, "existe")
	bin = filepath.Join(dir, "docker")
	script := `#!/bin/sh
echo "$*" >> "` + registro + `"
case "$1" in
  version) echo 27.0.0 ;;
  inspect)
    if [ ! -e "` + existe + `" ]; then
      echo "Error response from daemon: No such container: $5" >&2
      exit 1
    fi
    auth=""
    if [ -e "` + dir + `/auth" ] && [ "$FALSO_SIN_AUTH" != "1" ]; then auth="MP_UI_AUTH=$(cat "` + dir + `/auth")"; fi
    if [ -e "` + dir + `/detenido" ]; then
      echo 'false|{}|'
    elif [ "$FALSO_SIN_PUERTOS" = "1" ]; then
      echo "true|{\"1025/tcp\":[{\"HostIp\":\"0.0.0.0\",\"HostPort\":\"1025\"}],\"8025/tcp\":null}|$auth"
    else
      echo "true|{\"1025/tcp\":[{\"HostIp\":\"127.0.0.1\",\"HostPort\":\"49153\"}],\"8025/tcp\":[{\"HostIp\":\"127.0.0.1\",\"HostPort\":\"49154\"}]}|$auth"
    fi
    ;;
  run)
    if [ -n "$FALSO_ERR_RUN" ]; then
      echo "Unable to find image 'x' locally" >&2
      echo "$FALSO_ERR_RUN" >&2
      exit 125
    fi
    rm -f "` + dir + `/detenido"
    : > "` + existe + `"
    printf '%s' "$MP_UI_AUTH" > "` + dir + `/auth"
    echo 0123456789abcdef
    ;;
  rm)
    rm -f "` + dir + `/detenido"
    if [ -e "` + existe + `" ]; then rm -f "` + existe + `"; else
      echo "Error response from daemon: No such container: $3" >&2
      exit 1
    fi
    ;;
  ps)
    printf 'amnesia-correo-nub-nub-1|per/NUB-1|nub\nbasura\nmi-otro|x|y\n'
    ;;
esac
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, registro
}

func lineasCorreo(t *testing.T, registro string) []string {
	t.Helper()
	b, err := os.ReadFile(registro)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func ordenCorreo() OrdenCorreo {
	return OrdenCorreo{Nombre: "amnesia-correo-nub-nub-1", Entorno: "per/NUB-1", Workspace: "nub"}
}

func TestLevantarCorreoPublicaSoloEnLoopbackYSinPrivilegios(t *testing.T) {
	bin, registro := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	sc, err := c.LevantarCorreo(context.Background(), ordenCorreo())
	if err != nil {
		t.Fatal(err)
	}
	if sc.SMTP != 49153 || sc.HTTP != 49154 || sc.Nombre != "amnesia-correo-nub-nub-1" {
		t.Fatalf("puertos mal leídos: %+v", sc)
	}
	ls := lineasCorreo(t, registro)
	// buscar (no está) → quitar lo que hubiera → run → buscar los puertos.
	if len(ls) != 4 || !strings.HasPrefix(ls[0], "inspect ") || !strings.HasPrefix(ls[1], "rm -f ") ||
		!strings.HasPrefix(ls[2], "run ") || !strings.HasPrefix(ls[3], "inspect ") {
		t.Fatalf("secuencia inesperada: %q", ls)
	}
	run := ls[2]
	for _, quiero := range []string{
		"-d --name amnesia-correo-nub-nub-1",
		"--label amnesia.correo.entorno=per/NUB-1",
		"--label amnesia.correo.workspace=nub",
		"--publish 127.0.0.1::1025", "--publish 127.0.0.1::8025",
		"--security-opt no-new-privileges", "--cap-drop ALL",
		"--memory 256m", "--pids-limit 256",
		" " + ImagenCorreo,
	} {
		if !strings.Contains(run, quiero) {
			t.Errorf("falta %q en %q", quiero, run)
		}
	}
	// La contraseña de la bandeja va por el entorno del proceso docker, no por la
	// línea de comandos (que otros usuarios del equipo pueden leer).
	if !strings.Contains(run, "--env MP_UI_AUTH ") || strings.Contains(run, "MP_UI_AUTH=") {
		t.Errorf("la autenticación se pasa con --env sin valor: %q", run)
	}
	// Mailpit no anuncia AUTH por defecto: una app con SMTP_USER y SMTP_PASSWORD
	// (que siguen llegando del .env) fallaría con «server doesn't support AUTH» y
	// su correo nunca llegaría a la bandeja. Se acepta cualquier usuario, también
	// sin TLS (solo hay loopback). Ninguno de los dos valores es un secreto, así
	// que van con valor.
	for _, quiero := range []string{"--env MP_SMTP_AUTH_ACCEPT_ANY=1 ", "--env MP_SMTP_AUTH_ALLOW_INSECURE=1 "} {
		if !strings.Contains(run, quiero) {
			t.Errorf("falta %q en %q", quiero, run)
		}
	}
	auth, err := os.ReadFile(filepath.Join(filepath.Dir(bin), "auth"))
	if err != nil || !regexp.MustCompile(`^amnesia:[0-9a-f]{32}$`).Match(auth) {
		t.Fatalf("el proceso docker debía recibir MP_UI_AUTH=amnesia:<32 hex>: %q %v", auth, err)
	}
	if sc.Credencial != string(auth) || strings.Contains(run, string(auth)) || strings.Contains(strings.Join(ls, "\n"), string(auth)) {
		t.Errorf("la credencial del sidecar es la que recibió Mailpit y no aparece en argumentos: %q", sc.Credencial)
	}
	if strings.Contains(fmt.Sprintf("%v %+v %s", sc, sc, sc), string(auth)) {
		t.Error("imprimir el sidecar no debe mostrar la credencial")
	}
	// Nadie de fuera del equipo puede usar el SMTP, y no hay relay: ni 0.0.0.0, ni
	// puertos sin dirección, ni variables de Mailpit que reenvíen.
	for _, nunca := range []string{"0.0.0.0", "-p ", "MP_SMTP_RELAY", "--network host", "--privileged", "amnesia.tarjeta"} {
		if strings.Contains(run, nunca) {
			t.Errorf("el run no debe llevar %q: %q", nunca, run)
		}
	}
	if strings.HasSuffix(run, ":") || strings.Contains(run, "--publish 1025") {
		t.Errorf("los puertos deben ir con dirección: %q", run)
	}
}

func TestLevantarCorreoAdoptaUnoEnMarchaSinRecrearlo(t *testing.T) {
	bin, registro := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	if _, err := c.LevantarCorreo(context.Background(), ordenCorreo()); err != nil {
		t.Fatal(err)
	}
	antes := len(lineasCorreo(t, registro))
	sc, err := c.LevantarCorreo(context.Background(), ordenCorreo())
	if err != nil || sc.SMTP != 49153 {
		t.Fatalf("adopción: %+v %v", sc, err)
	}
	ls := lineasCorreo(t, registro)[antes:]
	if len(ls) != 1 || !strings.HasPrefix(ls[0], "inspect ") {
		t.Fatalf("adoptar solo consulta, sin run ni rm: %q", ls)
	}
}

// Un contenedor en marcha pero sin autenticación (de una versión anterior) deja
// la bandeja abierta a cualquier página: no se adopta, se recrea con contraseña.
func TestLevantarCorreoRecreaElQueNoTieneAutenticacion(t *testing.T) {
	bin, registro := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	if _, err := c.LevantarCorreo(context.Background(), ordenCorreo()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FALSO_SIN_AUTH", "1")
	if sc, ok, err := c.BuscarCorreo(context.Background(), "amnesia-correo-nub-nub-1"); err != nil || !ok || sc.Credencial != "" {
		t.Fatalf("buscar lo ve, sin credencial: %+v ok=%v err=%v", sc, ok, err)
	}
	antes := len(lineasCorreo(t, registro))
	// Tras recrearlo, el inspect de pega sigue diciendo «sin auth»: falla y no deja el contenedor.
	if _, err := c.LevantarCorreo(context.Background(), ordenCorreo()); err == nil || !strings.Contains(err.Error(), "autenticación") {
		t.Fatalf("sin autenticación no se da por bueno: %v", err)
	}
	ls := strings.Join(lineasCorreo(t, registro)[antes:], "\n")
	if !strings.Contains(ls, "rm -f ") || !strings.Contains(ls, "run -d") {
		t.Fatalf("se recrea en lugar de adoptar: %q", ls)
	}
	if lineas := lineasCorreo(t, registro); !strings.HasPrefix(lineas[len(lineas)-1], "rm -f ") {
		t.Fatalf("y no queda el contenedor sin autenticación: %q", lineas)
	}
}

func TestBuscarCorreoLeeLaCredencial(t *testing.T) {
	bin, _ := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	sc, err := c.LevantarCorreo(context.Background(), ordenCorreo())
	if err != nil {
		t.Fatal(err)
	}
	otro, ok, err := c.BuscarCorreo(context.Background(), "amnesia-correo-nub-nub-1")
	if err != nil || !ok || otro.Credencial != sc.Credencial || otro.Credencial == "" {
		t.Fatalf("readoptar da la misma credencial: %+v ok=%v err=%v", otro, ok, err)
	}
	// El formato de inspect solo pide la variable de autenticación, no el entorno entero.
	if strings.Contains(formatoInspeccionCorreo, "json .Config") || !strings.Contains(formatoInspeccionCorreo, "MP_UI_AUTH") {
		t.Fatalf("formato de inspect: %s", formatoInspeccionCorreo)
	}
}

func TestLevantarCorreoRecreaElDetenido(t *testing.T) {
	bin, registro := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	if _, err := c.LevantarCorreo(context.Background(), ordenCorreo()); err != nil {
		t.Fatal(err)
	}
	// El contenedor sigue existiendo pero está detenido: no cuenta como en marcha.
	if err := os.WriteFile(filepath.Join(filepath.Dir(bin), "detenido"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := c.BuscarCorreo(context.Background(), "amnesia-correo-nub-nub-1"); err != nil || ok {
		t.Fatalf("un contenedor detenido no cuenta como en marcha: ok=%v err=%v", ok, err)
	}
	antes := len(lineasCorreo(t, registro))
	sc, err := c.LevantarCorreo(context.Background(), ordenCorreo())
	if err != nil || sc.SMTP == 0 {
		t.Fatalf("recrear: %+v %v", sc, err)
	}
	ls := strings.Join(lineasCorreo(t, registro)[antes:], "\n")
	if !strings.Contains(ls, "rm -f ") || !strings.Contains(ls, "run -d") || strings.Index(ls, "rm -f ") > strings.Index(ls, "run -d") {
		t.Fatalf("lo detenido se quita y se recrea, en ese orden: %q", ls)
	}
}

func TestLevantarCorreoQuitaLoQueQuedoAMedias(t *testing.T) {
	bin, registro := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	t.Setenv("FALSO_ERR_RUN", "docker: Error response from daemon: port is already allocated.")
	_, err := c.LevantarCorreo(context.Background(), ordenCorreo())
	if err == nil {
		t.Fatal("el run falla: debía fallar")
	}
	// El motivo es la causa (última línea), no el progreso de la descarga.
	if !strings.Contains(err.Error(), "port is already allocated") || strings.Contains(err.Error(), "Unable to find image") {
		t.Fatalf("el error debe llevar la causa: %v", err)
	}
	ls := lineasCorreo(t, registro)
	if !strings.HasPrefix(ls[len(ls)-1], "rm -f ") {
		t.Fatalf("tras fallar se quita lo que pudo quedar: %q", ls)
	}
}

func TestLevantarCorreoSinPuertosEnLoopbackFalla(t *testing.T) {
	bin, registro := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	t.Setenv("FALSO_SIN_PUERTOS", "1")
	if _, err := c.LevantarCorreo(context.Background(), ordenCorreo()); err == nil || !strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("sin publicación en loopback debía fallar: %v", err)
	}
	ls := lineasCorreo(t, registro)
	if !strings.HasPrefix(ls[len(ls)-1], "rm -f ") {
		t.Fatalf("y no dejar el contenedor: %q", ls)
	}
}

func TestLevantarCorreoValidaLoQueVieneDeFuera(t *testing.T) {
	bin, registro := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	casos := map[string]OrdenCorreo{
		"nombre ajeno":       {Nombre: "otro", Entorno: "a/b", Workspace: "w"},
		"nombre con opción":  {Nombre: "amnesia-correo-x --privileged", Entorno: "a/b", Workspace: "w"},
		"imagen con opción":  {Nombre: "amnesia-correo-x", Imagen: "--privileged", Entorno: "a/b", Workspace: "w"},
		"imagen con espacio": {Nombre: "amnesia-correo-x", Imagen: "a b", Entorno: "a/b", Workspace: "w"},
		"etiqueta vacía":     {Nombre: "amnesia-correo-x", Entorno: "", Workspace: "w"},
		"etiqueta con salto": {Nombre: "amnesia-correo-x", Entorno: "a\nb", Workspace: "w"},
	}
	for nombre, o := range casos {
		if _, err := c.LevantarCorreo(context.Background(), o); err == nil {
			t.Errorf("%s: debía rechazarse", nombre)
		}
	}
	if _, err := os.Stat(registro); err == nil {
		t.Fatalf("nada inválido llega a docker: %q", lineasCorreo(t, registro))
	}
}

func TestQuitarCorreoEsIdempotente(t *testing.T) {
	bin, _ := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	// No existe: docker dice «No such container» y no es un error.
	if err := c.QuitarCorreo(context.Background(), "amnesia-correo-nub-nub-1"); err != nil {
		t.Fatalf("quitar lo que no existe: %v", err)
	}
	if err := c.QuitarCorreo(context.Background(), "ajeno"); err == nil {
		t.Fatal("un nombre que no es de amnesia no llega a docker")
	}
}

func TestListarCorreosSaltaLoQueNoEsDeAmnesia(t *testing.T) {
	bin, _ := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	refs, err := c.ListarCorreos(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0] != (RefCorreo{Nombre: "amnesia-correo-nub-nub-1", Entorno: "per/NUB-1", Workspace: "nub"}) {
		t.Fatalf("refs: %+v", refs)
	}
}

func TestDockerDisponibleSinDocker(t *testing.T) {
	c := &CLI{Bin: filepath.Join(t.TempDir(), "no-existe"), EsperaSondeo: time.Second}
	err := c.DockerDisponible(context.Background())
	if !errors.Is(err, ErrNoDisponible) || !strings.Contains(Motivo(err), "docker") {
		t.Fatalf("sin docker: %v", err)
	}
}

func TestDockerDisponibleNoExigeCompose(t *testing.T) {
	bin, registro := dockerDeCorreo(t)
	c := &CLI{Bin: bin}
	if err := c.DockerDisponible(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, l := range lineasCorreo(t, registro) {
		if strings.HasPrefix(l, "compose") {
			t.Fatalf("el atrapa-correos no necesita Compose: %q", l)
		}
	}
}

func TestParsearCorreoRespuestaInvalida(t *testing.T) {
	for _, s := range []string{"", "true", "true|no es json", "true|no es json|MP_UI_AUTH=a:b"} {
		if _, ok, err := parsearCorreo("n", s); ok || err == nil {
			t.Errorf("%q: debía ser un error (ok=%v err=%v)", s, ok, err)
		}
	}
}

func TestSinDockerSeDistingueDeUnFallo(t *testing.T) {
	// Sin el comando: ni buscar ni quitar fallan como un error de docker, sino
	// como «no hay Docker» (lo normal en un equipo que no lo usa).
	c := &CLI{Bin: filepath.Join(t.TempDir(), "no-existe")}
	if _, _, err := c.BuscarCorreo(context.Background(), "amnesia-correo-x"); !errors.Is(err, ErrNoDisponible) {
		t.Fatalf("buscar sin docker: %v", err)
	}
	if err := c.QuitarCorreo(context.Background(), "amnesia-correo-x"); !errors.Is(err, ErrNoDisponible) || Motivo(err) == "" {
		t.Fatalf("quitar sin docker: %v", err)
	}
	// Con el daemon parado, igual.
	if runtime.GOOS == "windows" {
		return
	}
	bin := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\necho 'Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?' >&2\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c = &CLI{Bin: bin}
	if err := c.QuitarCorreo(context.Background(), "amnesia-correo-x"); !errors.Is(err, ErrNoDisponible) || !strings.Contains(Motivo(err), "daemon") {
		t.Fatalf("quitar con el daemon parado: %v", err)
	}
	// Otro error de docker no es «sin Docker».
	script = "#!/bin/sh\necho 'Error response from daemon: conflict' >&2\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := c.QuitarCorreo(context.Background(), "amnesia-correo-x"); err == nil || errors.Is(err, ErrNoDisponible) {
		t.Fatalf("un fallo de docker no es «no disponible»: %v", err)
	}
}
