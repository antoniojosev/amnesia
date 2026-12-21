package yamlmigra

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var mapa = Mapa{
	"cierre":                         "closing",
	"closing.modelo":                 "model",
	"repos.gestionados":              "managed",
	"integraciones":                  "integrations",
	"integrations.secretos":          "secrets",
	"integrations.secrets.*.comando": "command",
}

func TestMigrarAnidadoYMezcla(t *testing.T) {
	src := "# cabecera\ncierre: {modelo: haiku} # fin\nclosing2: 1\nrepos:\n  gestionados: [a]\n  contexto: []\nintegrations:\n  secretos:\n    cargar: { comando: x }\n    share: { comando: y }\n"
	out, cambios := Bytes([]byte(src), mapa)
	quiero := []string{"cierre → closing", "closing.modelo → model", "repos.gestionados → managed", "integrations.secretos → secrets", "integrations.secrets.cargar → ", "integrations.secrets.share.comando → command"}
	_ = quiero
	got := strings.Join(cambios, "\n")
	for _, c := range []string{"cierre → closing", "closing.modelo → model", "repos.gestionados → managed", "integrations.secretos → secrets", "integrations.secrets.cargar.comando → command", "integrations.secrets.share.comando → command"} {
		if !strings.Contains(got, c) {
			t.Errorf("falta %q en:\n%s", c, got)
		}
	}
	txt := string(out)
	for _, q := range []string{"# cabecera", "# fin", "closing:", "model: haiku", "managed: [a]", "contexto: []", "secrets:", "cargar:", "command: x"} {
		if !strings.Contains(txt, q) {
			t.Errorf("falta %q en:\n%s", q, txt)
		}
	}
	if strings.Contains(txt, "gestionados") || strings.Contains(txt, "comando") {
		t.Errorf("quedaron claves antiguas:\n%s", txt)
	}
	var m map[string]any
	if err := yaml.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
}

func TestSinCambiosDevuelveElMismoTexto(t *testing.T) {
	src := []byte("closing:   {model: haiku}\n")
	out, cambios := Bytes(src, mapa)
	if cambios != nil || string(out) != string(src) {
		t.Fatalf("%q %v", out, cambios)
	}
	if out, c := Bytes([]byte("cierre: ["), mapa); c != nil || string(out) != "cierre: [" {
		t.Fatalf("yaml roto: %q %v", out, c)
	}
}

func TestNoPisaLaClaveNueva(t *testing.T) {
	out, cambios := Bytes([]byte("cierre: {modelo: a}\nclosing: {model: b}\n"), mapa)
	if len(cambios) != 0 || !strings.Contains(string(out), "cierre:") {
		t.Fatalf("%q %v", out, cambios)
	}
}

func TestArchivoReescribeConRespaldo(t *testing.T) {
	d := t.TempDir()
	ruta := filepath.Join(d, "config.yaml")
	orig := "cierre: {modelo: haiku}\n"
	os.WriteFile(ruta, []byte(orig), 0o600)
	out := Archivo(ruta, []byte(orig), mapa)
	if !strings.Contains(string(out), "closing:") {
		t.Fatalf("%q", out)
	}
	b, _ := os.ReadFile(ruta)
	if string(b) != string(out) {
		t.Fatalf("archivo: %q", b)
	}
	r, err := os.ReadFile(ruta + SufijoRespaldo)
	if err != nil || string(r) != orig {
		t.Fatalf("respaldo: %q %v", r, err)
	}
	if st, _ := os.Stat(ruta); st.Mode().Perm() != 0o600 {
		t.Errorf("permisos: %v", st.Mode())
	}
	// Segunda vez: nada que hacer, el respaldo no se toca.
	if out2 := Archivo(ruta, out, mapa); string(out2) != string(out) {
		t.Fatal("segunda pasada cambió algo")
	}
	ents, _ := os.ReadDir(d)
	if len(ents) != 2 {
		t.Fatalf("archivos: %v", ents)
	}
}
