package ajustes

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/yamlmigra"
)

func cambios(kv ...string) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = json.RawMessage(kv[i+1])
	}
	return m
}

const original = `# config de prueba
host: pc # el nombre
log:
  level: info # comentario de nivel
permissions:
  wait_s: 60
`

func archivo(t *testing.T, contenido string, validar func([]byte) error) Archivo {
	t.Helper()
	ruta := filepath.Join(t.TempDir(), "config.yaml")
	if contenido != "" {
		if err := os.WriteFile(ruta, []byte(contenido), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Archivo{Ruta: ruta, Defs: Host, Crear: true, Validar: validar}
}

func leerArchivo(t *testing.T, a Archivo) string {
	t.Helper()
	b, err := os.ReadFile(a.Ruta)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCambiarConservaComentariosYOtrasClaves(t *testing.T) {
	a := archivo(t, original, nil)
	v, err := a.Cambiar(cambios("log.level", `"debug"`, "channel.max_per_hour", `10`, "permissions.destructive", `["rm -rf","DROP"]`), true)
	if err != nil {
		t.Fatal(err)
	}
	if v["log.level"] != "debug" || v["channel.max_per_hour"] != 10 {
		t.Fatalf("valores: %v", v)
	}
	if l, _ := v["permissions.destructive"].([]string); len(l) != 2 {
		t.Fatalf("lista: %v", v["permissions.destructive"])
	}
	txt := leerArchivo(t, a)
	for _, s := range []string{"# config de prueba", "host: pc", "# el nombre", "level: debug", "# comentario de nivel", "wait_s: 60", "max_per_hour: 10"} {
		if !strings.Contains(txt, s) {
			t.Errorf("falta %q en:\n%s", s, txt)
		}
	}
	if st, _ := os.Stat(a.Ruta); st.Mode().Perm() != 0o600 {
		t.Errorf("permisos %v", st.Mode().Perm())
	}
}

func TestNullQuitaLaClaveYElMapaVacio(t *testing.T) {
	a := archivo(t, original, nil)
	if _, err := a.Cambiar(cambios("permissions.wait_s", `null`), true); err != nil {
		t.Fatal(err)
	}
	txt := leerArchivo(t, a)
	if strings.Contains(txt, "wait_s") || strings.Contains(txt, "permissions:") {
		t.Fatalf("debió quitar la clave y el mapa vacío:\n%s", txt)
	}
}

func TestRechazaLoQueNoEstaEnLaLista(t *testing.T) {
	a := archivo(t, original, nil)
	casos := []map[string]json.RawMessage{
		cambios("host", `"otro"`),                  // identidad: no editable
		cambios("integrations.kip.token", `"x"`),   // fuera de la lista
		cambios("log.level", `"verboso"`),          // fuera de opciones
		cambios("permissions.wait_s", `601`),       // fuera de límites
		cambios("permissions.wait_s", `"60"`),      // tipo equivocado
		cambios("person", `"ana\nhost: x"`),        // salto de línea: no inyecta claves
		cambios("permissions.destructive", `"rm"`), // no es lista
		{}, // nada que cambiar
	}
	for i, c := range casos {
		if _, err := a.Cambiar(c, true); !errors.Is(err, ErrInvalido) {
			t.Errorf("caso %d: err = %v, se esperaba ErrInvalido", i, err)
		}
	}
	if leerArchivo(t, a) != original {
		t.Fatal("el archivo no debía cambiar")
	}
}

func TestSoloLocal(t *testing.T) {
	a := archivo(t, original, nil)
	if _, err := a.Cambiar(cambios("allow_network", `true`), false); !errors.Is(err, ErrSoloLocal) {
		t.Fatalf("err = %v", err)
	}
	if _, err := a.Cambiar(cambios("allow_network", `true`), true); err != nil {
		t.Fatal(err)
	}
}

func TestSiNoValidaNoEscribe(t *testing.T) {
	a := archivo(t, original, func(b []byte) error {
		if strings.Contains(string(b), "level: warn") {
			return errors.New("no me gusta")
		}
		return nil
	})
	if _, err := a.Cambiar(cambios("log.level", `"warn"`), true); !errors.Is(err, ErrInvalido) {
		t.Fatalf("err = %v", err)
	}
	if leerArchivo(t, a) != original {
		t.Fatal("el archivo no debía cambiar")
	}
}

func TestCreaElArchivoSiFalta(t *testing.T) {
	a := archivo(t, "", nil)
	if _, err := a.Cambiar(cambios("sensor.length_s", `45`), true); err != nil {
		t.Fatal(err)
	}
	if txt := leerArchivo(t, a); !strings.Contains(txt, "sensor:") || !strings.Contains(txt, "length_s: 45") {
		t.Fatalf("archivo:\n%s", txt)
	}
	v, err := a.Leer()
	if err != nil || v["sensor.length_s"] != 45 {
		t.Fatalf("leer: %v %v", v, err)
	}
}

func TestValoresDe(t *testing.T) {
	type cfg struct {
		Log struct {
			Nivel string `yaml:"level"`
		} `yaml:"log"`
		Canal struct {
			Channels bool `yaml:"channels"`
		} `yaml:"channel"`
	}
	var c cfg
	c.Log.Nivel = "info"
	v := ValoresDe(c, Host)
	if v["log.level"] != "info" || v["channel.channels"] != false {
		t.Fatalf("valores: %v", v)
	}
}

// Con Migracion, un archivo que aún tiene las claves antiguas se lee por las
// nuevas y, al cambiarlo, queda escrito con las nuevas (comentarios incluidos).
func TestMigracionAlLeerYCambiar(t *testing.T) {
	a := archivo(t, original, nil)
	// Volvemos a escribir el archivo como estaba antes del cambio de idioma.
	antiguo := "# config de prueba\nhost: pc # el nombre\nlog:\n  nivel: info # comentario de nivel\npermisos:\n  espera_s: 60\n"
	os.WriteFile(a.Ruta, []byte(antiguo), 0o600)
	a.Migracion = yamlmigra.Mapa{"log.nivel": "level", "permisos": "permissions", "permissions.espera_s": "wait_s"}
	v, err := a.Leer()
	if err != nil || v["log.level"] != "info" || v["permissions.wait_s"] != 60 {
		t.Fatalf("leer: %v %v", v, err)
	}
	if _, err := a.Cambiar(cambios("log.level", `"debug"`), true); err != nil {
		t.Fatal(err)
	}
	txt := leerArchivo(t, a)
	for _, s := range []string{"# config de prueba", "# el nombre", "level: debug # comentario de nivel", "permissions:", "wait_s: 60"} {
		if !strings.Contains(txt, s) {
			t.Errorf("falta %q en:\n%s", s, txt)
		}
	}
	if strings.Contains(txt, "nivel:") || strings.Contains(txt, "permisos:") || strings.Contains(txt, "espera_s") {
		t.Fatalf("quedaron claves antiguas:\n%s", txt)
	}
}
