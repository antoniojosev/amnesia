package kip

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

const clave = "CLAVEsecretaMUYlarga123"

// kipFalso es un `kip` de mentira que habla el contrato documentado en el README
// de kip («Use kip from scripts»): push --json imprime {url,id,expires_at,
// max_reads}; pull --stdout imprime el contenido y gasta la lectura. Apunta cada
// invocación en args.log y guarda lo empujado en store-N.
const kipFalso = `#!/bin/sh
d=$(dirname "$0")
echo "$@" >> "$d/args.log"
case "$1" in
push)
  n=$(cat "$d/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$d/n"
  cp "$2" "$d/store-$n"
  echo "$(basename "$2")" > "$d/nombre-$n"
  printf '{"url":"https://kip.example.com/s/id%s#` + clave + `","id":"id%s","expires_at":"2026-10-14T10:00:00Z","max_reads":1}\n' $n $n
  ;;
pull)
  id=${2##*/s/}; id=${id%%#*}; n=${id#id}
  if [ -f "$d/store-$n" ]; then
    cat "$d/store-$n"; rm "$d/store-$n"
  else
    echo "no se pudo leer $2: secreto no encontrado, caducado o ya leído (clave #` + clave + `)" >&2
    exit 1
  fi
  ;;
esac
`

func instalarFalso(t *testing.T, guion string) (ruta, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("kip falso es un script sh")
	}
	dir = t.TempDir()
	ruta = filepath.Join(dir, "kip")
	if err := os.WriteFile(ruta, []byte(guion), 0o755); err != nil {
		t.Fatal(err)
	}
	return ruta, dir
}

func argsLog(t *testing.T, dir string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "args.log"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestCompartirUsaElPresetDelPlan(t *testing.T) {
	ruta, dir := instalarFalso(t, kipFalso)
	tmp := t.TempDir()
	s := Nuevo(Config{Temporal: tmp}).Secretos(ruta)
	vars := map[string]string{"B": "con espacios", "A": "1"}

	l, err := s.Compartir(context.Background(), vars, contratos.OpcionesCompartir{})
	if err != nil {
		t.Fatal(err)
	}
	if l.URL != "https://kip.example.com/s/id1#"+clave {
		t.Errorf("el enlace se devuelve entero, con su fragmento: %q", l.URL)
	}
	if want := time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC); !l.Caduca.Equal(want) {
		t.Errorf("caduca: %v", l.Caduca)
	}
	// kip push <archivo> --json --reads 1 --ttl 86400
	args := argsLog(t, dir)
	if len(args) != 1 || !strings.HasSuffix(strings.Fields(args[0])[1], ".env") ||
		!strings.HasSuffix(args[0], " --json --reads 1 --ttl 86400") || !strings.HasPrefix(args[0], "push ") {
		t.Errorf("argumentos: %q", args)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "store-1")); string(b) != "A=1\nB=\"con espacios\"\n" {
		t.Errorf("lo empujado: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "nombre-1")); strings.TrimSpace(string(b)) != ".env" {
		t.Errorf("el archivo se llama .env: %q", b)
	}
	// El archivo temporal no queda.
	if ents, _ := os.ReadDir(tmp); len(ents) != 0 {
		t.Errorf("quedó el temporal con las variables: %v", ents)
	}
}

func TestCompartirConOpciones(t *testing.T) {
	ruta, dir := instalarFalso(t, kipFalso)
	s := Nuevo(Config{}).Secretos(ruta)
	if _, err := s.Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{TTL: 90 * time.Minute, MaxLecturas: 3}); err != nil {
		t.Fatal(err)
	}
	if a := argsLog(t, dir)[0]; !strings.HasSuffix(a, " --json --reads 3 --ttl 5400") {
		t.Errorf("argumentos: %q", a)
	}
}

func TestTraerDevuelveLasVariablesYGastaLaLectura(t *testing.T) {
	ruta, dir := instalarFalso(t, kipFalso)
	s := Nuevo(Config{}).Secretos(ruta)
	l, err := s.Compartir(context.Background(), map[string]string{"A": "1", "B": "x y"}, contratos.OpcionesCompartir{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Traer(context.Background(), l.URL)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"A": "1", "B": "x y"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if a := argsLog(t, dir); a[1] != "pull "+l.URL+" --stdout" {
		t.Errorf("argumentos de pull: %q", a[1])
	}
	// Una lectura: la segunda falla y el error no cita el enlace ni la clave.
	_, err = s.Traer(context.Background(), l.URL)
	if err == nil {
		t.Fatal("el enlace de una lectura no se puede traer dos veces")
	}
	for _, malo := range []string{clave, l.URL, "kip.example.com/s/id1#"} {
		if strings.Contains(err.Error(), malo) {
			t.Errorf("el error cita %q: %v", malo, err)
		}
	}
	if !strings.Contains(err.Error(), "ya leído") {
		t.Errorf("debe conservar lo útil de stderr: %v", err)
	}
}

func TestTraerNoLeeUnContenidoQueNoEsEnv(t *testing.T) {
	ruta, _ := instalarFalso(t, "#!/bin/sh\necho 'esto no es un env'\n")
	_, err := Nuevo(Config{}).Secretos(ruta).Traer(context.Background(), "https://kip.example.com/s/x#"+clave)
	if err == nil || !strings.Contains(err.Error(), "no es un .env") || strings.Contains(err.Error(), "esto no es") {
		t.Errorf("got %v", err)
	}
}

func TestTraerValidaElEnlace(t *testing.T) {
	ruta, dir := instalarFalso(t, kipFalso)
	s := Nuevo(Config{}).Secretos(ruta)
	for _, l := range []string{"", "--stdout", "-o /etc/x", "ftp://x/s/a#b", "kip.example.com/s/a#b", "https://x/s/a b#c", "https://x/s/a\n#c", "https://x/" + strings.Repeat("a", maxEnlace)} {
		if _, err := s.Traer(context.Background(), l); err == nil {
			t.Errorf("%q debería rechazarse", l)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "args.log")); err == nil {
		t.Error("un enlace inválido no debe llegar a ejecutar kip")
	}
}

// Sin kip, compartir y traer son ErrNoSoportado, explicado y con cómo instalarlo.
func TestSinKipEsNoSoportadoExplicado(t *testing.T) {
	buscar := func(string) (string, error) { return "", exec.ErrNotFound }
	s := Nuevo(Config{Buscar: buscar}).Secretos("")

	if ok, motivo, ayuda := s.Disponibilidad(context.Background()); ok || !strings.Contains(motivo, "no está instalado") || !strings.Contains(ayuda, "kip config set --server") {
		t.Errorf("Disponibilidad: %v %q %q", ok, motivo, ayuda)
	}
	_, err := s.Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{})
	if !errors.Is(err, contratos.ErrNoSoportado) || !errors.Is(err, ErrNoInstalado) && !strings.Contains(err.Error(), "no está instalado") {
		t.Fatalf("Compartir: %v", err)
	}
	for _, quiero := range []string{"no está instalado", "kip config set --server", "integraciones.secretos.compartir.ruta", "comando"} {
		if !strings.Contains(err.Error(), quiero) {
			t.Errorf("Compartir debe explicar (%q): %v", quiero, err)
		}
	}
	if _, err := s.Traer(context.Background(), "https://kip.example.com/s/x#k"); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Errorf("Traer: %v", err)
	}
}

func TestRutaConfiguradaQueNoSirve(t *testing.T) {
	s := Nuevo(Config{}).Secretos(filepath.Join(t.TempDir(), "no-existe"))
	ok, motivo, ayuda := s.Disponibilidad(context.Background())
	if ok || !strings.Contains(motivo, "ruta configurada") || !strings.Contains(ayuda, "la configurada hoy no sirve") {
		t.Errorf("%v %q %q", ok, motivo, ayuda)
	}
	if _, err := s.Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{}); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Errorf("Compartir: %v", err)
	}
}

func TestDisponibleConKip(t *testing.T) {
	ruta, _ := instalarFalso(t, kipFalso)
	if ok, _, _ := Nuevo(Config{}).Secretos(ruta).Disponibilidad(context.Background()); !ok {
		t.Error("con kip debe estar disponible")
	}
}

func TestCompartirFalla(t *testing.T) {
	t.Run("sin variables", func(t *testing.T) {
		ruta, _ := instalarFalso(t, kipFalso)
		if _, err := Nuevo(Config{}).Secretos(ruta).Compartir(context.Background(), nil, contratos.OpcionesCompartir{}); err == nil {
			t.Error("sin variables no hay nada que compartir")
		}
	})
	t.Run("nombre inválido", func(t *testing.T) {
		ruta, dir := instalarFalso(t, kipFalso)
		if _, err := Nuevo(Config{}).Secretos(ruta).Compartir(context.Background(), map[string]string{"1 MAL": "x"}, contratos.OpcionesCompartir{}); err == nil {
			t.Error("debería rechazarse")
		}
		if _, err := os.Stat(filepath.Join(dir, "args.log")); err == nil {
			t.Error("no debe llegar a kip")
		}
	})
	t.Run("kip sale con error", func(t *testing.T) {
		ruta, _ := instalarFalso(t, "#!/bin/sh\necho 'servidor no configurado: kip config set --server' >&2\nexit 1\n")
		_, err := Nuevo(Config{}).Secretos(ruta).Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{})
		if err == nil || !strings.Contains(err.Error(), "código 1") || !strings.Contains(err.Error(), "servidor no configurado") || errors.Is(err, contratos.ErrNoSoportado) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("salida que no es JSON", func(t *testing.T) {
		ruta, _ := instalarFalso(t, "#!/bin/sh\necho 'https://kip.example.com/s/x#"+clave+"'\n")
		_, err := Nuevo(Config{}).Secretos(ruta).Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{})
		if err == nil || strings.Contains(err.Error(), clave) {
			t.Errorf("no debe citar la salida: %v", err)
		}
	})
	t.Run("JSON sin url", func(t *testing.T) {
		ruta, _ := instalarFalso(t, "#!/bin/sh\necho '{\"id\":\"x\"}'\n")
		if _, err := Nuevo(Config{}).Secretos(ruta).Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{}); err == nil || !strings.Contains(err.Error(), "url") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("plazo", func(t *testing.T) {
		ruta, _ := instalarFalso(t, "#!/bin/sh\nsleep 5\n")
		t0 := time.Now()
		_, err := Nuevo(Config{Plazo: 200 * time.Millisecond}).Secretos(ruta).Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{})
		if err == nil || !strings.Contains(err.Error(), "tiempo máximo") || time.Since(t0) > 4*time.Second {
			t.Errorf("got %v tras %v", err, time.Since(t0))
		}
		// La API traduce el plazo agotado a 504: el error tiene que decir que lo fue.
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("el error del plazo debe envolver context.DeadlineExceeded: %v", err)
		}
	})
}

func TestCargarNoEsDeKip(t *testing.T) {
	if _, err := Nuevo(Config{}).Secretos("").Cargar(context.Background(), contratos.Workspace{}); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Errorf("got %v", err)
	}
}

// kip corre con un entorno mínimo: no hereda secretos del daemon.
func TestKipNoHeredaElEntornoDelDaemon(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", "no-debe-llegar")
	ruta, dir := instalarFalso(t, "#!/bin/sh\nenv > \"$(dirname \"$0\")/env.txt\"\necho '{\"url\":\"https://k/s/a#b\"}'\n")
	if _, err := Nuevo(Config{}).Secretos(ruta).Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "env.txt"))
	if strings.Contains(string(b), "no-debe-llegar") {
		t.Error("kip heredó el entorno del daemon")
	}
}

func TestLimpiarQuitaEnlaceYClave(t *testing.T) {
	enlace := "https://kip.example.com/s/abc#" + clave
	got := limpiar("fallo con "+enlace+" y la clave "+clave+" y #OTRACLAVEmuylarga9999", secretosDe(enlace))
	for _, malo := range []string{clave, "kip.example.com", "OTRACLAVE"} {
		if strings.Contains(got, malo) {
			t.Errorf("sigue %q en %q", malo, got)
		}
	}
}
