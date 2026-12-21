package secretos

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/proveedor"
)

func escribir(t *testing.T, raiz, texto string, modo os.FileMode) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(raiz, Archivo), []byte(texto), modo); err != nil {
		t.Fatal(err)
	}
}

func leerTexto(t *testing.T, raiz string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(raiz, Archivo))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCargarLeeElEnvDelWorkspace(t *testing.T) {
	raiz := t.TempDir()
	escribir(t, raiz, "# credenciales\nexport DB_URL=postgres://u:p@h/db\nTOKEN=\"a b#c\"\nVACIA=\n", 0o600)
	got, err := Propio{}.Cargar(context.Background(), contratos.Workspace{Nombre: "w", Raiz: raiz})
	if err != nil {
		t.Fatal(err)
	}
	quiero := map[string]string{"DB_URL": "postgres://u:p@h/db", "TOKEN": "a b#c", "VACIA": ""}
	if !reflect.DeepEqual(got, quiero) {
		t.Errorf("got %v", got)
	}
}

func TestCargarSinEnvNiRaizNoEsError(t *testing.T) {
	for _, raiz := range []string{"", t.TempDir()} {
		got, err := Propio{}.Cargar(context.Background(), contratos.Workspace{Raiz: raiz})
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("raiz %q: %v %v", raiz, got, err)
		}
	}
}

// Un .env roto se explica por línea y no cita el valor.
func TestCargarEnvRotoNoCitaElValor(t *testing.T) {
	raiz := t.TempDir()
	escribir(t, raiz, "OK=1\nCLAVE=\"sin-cerrar-supersecreto\n", 0o600)
	_, err := Leer(raiz)
	if err == nil || !strings.Contains(err.Error(), "línea 2") {
		t.Fatalf("debe decir la línea: %v", err)
	}
	if strings.Contains(err.Error(), "supersecreto") {
		t.Errorf("el error cita el valor: %v", err)
	}
}

func TestCargarRechazaLoQueNoEsUnArchivoNormal(t *testing.T) {
	raiz := t.TempDir()
	if err := os.Mkdir(filepath.Join(raiz, Archivo), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Leer(raiz); !errors.Is(err, ErrArchivo) {
		t.Errorf("un directorio no es un .env: %v", err)
	}
	raiz = t.TempDir()
	escribir(t, raiz, strings.Repeat("A=1\n", maxBytes/4+10), 0o600)
	if _, err := Leer(raiz); !errors.Is(err, ErrArchivo) {
		t.Errorf("uno enorme no es un .env: %v", err)
	}
}

func TestPropioNoComparteNiTrae(t *testing.T) {
	if _, err := (Propio{}).Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{}); !errors.Is(err, contratos.ErrNoSoportado) || !strings.Contains(err.Error(), "integraciones.secretos.compartir") {
		t.Errorf("Compartir: %v", err)
	}
	if _, err := (Propio{}).Traer(context.Background(), "x"); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Errorf("Traer: %v", err)
	}
}

func TestComparar(t *testing.T) {
	local := map[string]string{"IGUAL": "1", "CAMBIA": "viejo", "SOLO_LOCAL": "x"}
	entrante := map[string]string{"IGUAL": "1", "CAMBIA": "nuevo", "NUEVA_B": "b", "NUEVA_A": "a"}
	d := Comparar(local, entrante)
	quiero := Diferencia{
		Nuevas: []string{"NUEVA_A", "NUEVA_B"}, Cambiadas: []string{"CAMBIA"},
		Iguales: []string{"IGUAL"}, SoloLocales: []string{"SOLO_LOCAL"},
	}
	if !reflect.DeepEqual(d, quiero) || !d.Hay() {
		t.Errorf("got %+v", d)
	}
	if d := Comparar(local, map[string]string{"IGUAL": "1"}); d.Hay() {
		t.Errorf("sin nuevas ni cambiadas no hay nada que aplicar: %+v", d)
	}
}

func TestMezclarConservaElResto(t *testing.T) {
	raiz := t.TempDir()
	escribir(t, raiz, "# base\nA=1\nexport B=2\n\nC=3 # tres\n", 0o640)
	if err := Mezclar(raiz, map[string]string{"B": "dos", "Z": "z z", "N": "n"}); err != nil {
		t.Fatal(err)
	}
	quiero := "# base\nA=1\nexport B=dos\n\nC=3 # tres\nN=n\nZ=\"z z\"\n"
	if got := leerTexto(t, raiz); got != quiero {
		t.Errorf("got %q", got)
	}
	if fi, _ := os.Stat(filepath.Join(raiz, Archivo)); fi.Mode().Perm() != 0o640 {
		t.Errorf("debe conservar los permisos: %v", fi.Mode().Perm())
	}
	// No quedan temporales.
	ents, _ := os.ReadDir(raiz)
	if len(ents) != 1 {
		t.Errorf("sobran archivos: %v", ents)
	}
}

func TestMezclarCreaElArchivoPrivado(t *testing.T) {
	raiz := t.TempDir()
	if err := Mezclar(raiz, map[string]string{"B": "2", "A": "1"}); err != nil {
		t.Fatal(err)
	}
	if got := leerTexto(t, raiz); got != "A=1\nB=2\n" {
		t.Errorf("got %q", got)
	}
	if fi, _ := os.Stat(filepath.Join(raiz, Archivo)); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("un .env nuevo es 0600: %v", fi.Mode().Perm())
	}
}

func TestMezclarRespetaElSaltoCRLF(t *testing.T) {
	raiz := t.TempDir()
	escribir(t, raiz, "A=1\r\nB=2\r\n", 0o600)
	if err := Mezclar(raiz, map[string]string{"B": "3", "C": "4"}); err != nil {
		t.Fatal(err)
	}
	if got := leerTexto(t, raiz); got != "A=1\r\nB=3\r\nC=4\r\n" {
		t.Errorf("got %q", got)
	}
}

func TestMezclarAñadeSaltoSiElArchivoNoTerminabaEnUno(t *testing.T) {
	raiz := t.TempDir()
	escribir(t, raiz, "A=1", 0o600)
	if err := Mezclar(raiz, map[string]string{"B": "2"}); err != nil {
		t.Fatal(err)
	}
	if got := leerTexto(t, raiz); got != "A=1\nB=2\n" {
		t.Errorf("got %q", got)
	}
}

func TestMezclarNoEscribeATravesDeEnlaces(t *testing.T) {
	raiz, otro := t.TempDir(), t.TempDir()
	destino := filepath.Join(otro, "real.env")
	if err := os.WriteFile(destino, []byte("X=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(destino, filepath.Join(raiz, Archivo)); err != nil {
		t.Skip("sin enlaces simbólicos:", err)
	}
	if err := Mezclar(raiz, map[string]string{"A": "1"}); !errors.Is(err, ErrArchivo) {
		t.Errorf("debe negarse: %v", err)
	}
	if b, _ := os.ReadFile(destino); string(b) != "X=1\n" {
		t.Errorf("el destino del enlace cambió: %q", b)
	}
}

func TestMezclarValidaYPideRaiz(t *testing.T) {
	if err := Mezclar("", map[string]string{"A": "1"}); !errors.Is(err, ErrSinRaiz) {
		t.Errorf("sin raíz: %v", err)
	}
	if err := Mezclar(t.TempDir(), map[string]string{"1MAL": "x"}); err == nil {
		t.Error("un nombre inválido no se escribe")
	}
	if err := Mezclar(filepath.Join(t.TempDir(), "no-existe"), map[string]string{"A": "1"}); !errors.Is(err, ErrArchivo) {
		t.Errorf("raíz inexistente: %v", err)
	}
}

// Lo que se escribe es lo que se lee de vuelta, también con valores incómodos.
func TestFormatearViajaDeIdaYVuelta(t *testing.T) {
	valores := []string{
		"", "simple", "con espacios", "con # almohadilla", `comillas "dobles" y 'simples'`,
		"salto\nde línea", "tab\tdentro", "barra \\ invertida", "dolar $HOME y ${X}", "=igual", "ñandú — ü",
		"termina con barra \\", `"empieza con comilla`, "  espacios en los bordes  ", "a=b=c", "cr\rcr",
	}
	vars := map[string]string{}
	for i, v := range valores {
		vars["V"+string(rune('A'+i))] = v
	}
	b := Serializar(vars)
	got, err := proveedor.ParsearEnv(b)
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if !reflect.DeepEqual(got, vars) {
		for k, v := range vars {
			if got[k] != v {
				t.Errorf("%s: escrito %q, leído %q (línea %q)", k, v, got[k], Formatear(v))
			}
		}
	}
}
