package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/yamlmigra"
)

const configAntigua = `# config de prueba
host: pc
persona: ana # autora
escuchar: "127.0.0.1:9811"
permitir_red: false
hosts_permitidos: [mipc.local]
log:
  nivel: debug
cierre:
  modelo: sonnet
peers: { orquestador: true }
integraciones:
  procesos: propio
  errores: { proveedor: trapline, ruta: /opt/trapline }
  secretos:
    cargar: { comando: "doppler secrets download", timeout_s: 9 }
    compartir: { proveedor: kip }
  correo: { activo: true, imagen: axllent/mailpit:v1 }
snapshots: { max_por_entorno: 3, max_mb: 10 }
sensor: { largo_s: 45 }
canal: { max_por_hora: 3, max_tokens: 200, channels: true }
hilos: { archivar_dias: 30 }
permisos:
  espera_s: 5
  destructivos: [kubectl delete]
prs: { refresco_s: 60, max_por_ciclo: 7 }
`

func TestCargarMigraClavesAntiguasYDejaRespaldo(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	os.WriteFile(f, []byte(configAntigua), 0o600)
	c, err := cargarPara("linux", "h", d)
	if err != nil {
		t.Fatal(err)
	}
	if c.Persona != "ana" || c.Escuchar != "127.0.0.1:9811" || len(c.HostsPermitidos) != 1 || c.Log.Nivel != "debug" || c.Cierre.Modelo != "sonnet" || !c.Peers.Orquestador {
		t.Fatalf("%+v", c)
	}
	i := c.Integraciones
	if i.Procesos != "propio" || i.Errores.Proveedor != "trapline" || i.Errores.Ruta != "/opt/trapline" || len(i.Secretos.Cargar.Comando) != 3 || i.Secretos.Cargar.TimeoutS != 9 || i.Secretos.Compartir.Proveedor != "kip" || !i.ArrancaCorreoConElEntorno() || i.Correo.Imagen != "axllent/mailpit:v1" {
		t.Fatalf("integraciones: %+v", i)
	}
	if c.Snapshots.MaxPorEntorno != 3 || c.Sensor.LargoS != 45 || c.Canal.MaxPorHora != 3 || !c.Canal.Channels || c.Hilos.ArchivarDias != 30 || c.Permisos.EsperaS != 5 || len(c.Permisos.Destructivos) != 1 || c.PRs.RefrescoS != 60 || c.PRs.MaxPorCiclo != 7 {
		t.Fatalf("%+v", c)
	}
	b, _ := os.ReadFile(f)
	txt := string(b)
	for _, q := range []string{"# config de prueba", "person: ana # autora", "listen:", "allow_network: false", "allowed_hosts:", "  level: debug", "closing:", "  model: sonnet", "orchestrator: true", "integrations:", "processes: propio", "errors: {provider: trapline, path: /opt/trapline}", "secrets:", "load: {command:", "share: {provider: kip}", "mail: {enabled: true, image:", "max_per_env: 3", "length_s: 45", "channel: {max_per_hour: 3", "threads: {archive_days: 30}", "permissions:", "  wait_s: 5", "  destructive:", "prs: {refresh_s: 60, max_per_cycle: 7}"} {
		if !strings.Contains(txt, q) {
			t.Errorf("falta %q en el archivo migrado:\n%s", q, txt)
		}
	}
	for _, viejo := range []string{"persona", "escuchar", "permitir_red", "nivel", "modelo", "orquestador", "integraciones", "procesos", "errores", "proveedor", "comando", "secretos", "cargar", "compartir", "correo", "activo", "imagen", "max_por_entorno", "largo_s", "canal", "max_por_hora", "hilos", "archivar", "permisos", "espera_s", "destructivos", "refresco_s", "max_por_ciclo"} {
		if strings.Contains(txt, viejo) {
			t.Errorf("queda la clave antigua %q:\n%s", viejo, txt)
		}
	}
	r, err := os.ReadFile(f + yamlmigra.SufijoRespaldo)
	if err != nil || string(r) != configAntigua {
		t.Fatalf("respaldo: %v %q", err, r)
	}
	// Una segunda carga ya no cambia nada.
	st1, _ := os.Stat(f)
	if _, err := cargarPara("linux", "h", d); err != nil {
		t.Fatal(err)
	}
	st2, _ := os.Stat(f)
	if st1.ModTime() != st2.ModTime() || st1.Size() != st2.Size() {
		t.Error("la segunda carga volvió a escribir el archivo")
	}
}

func TestCargarArchivoNuevoNoSeToca(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	nuevo := "host: pc\nperson: ana\nlisten: \"127.0.0.1:9811\"\nlog: {level: warn}\nintegrations: {processes: pm}\n"
	os.WriteFile(f, []byte(nuevo), 0o600)
	c, err := cargarPara("linux", "h", d)
	if err != nil || c.Persona != "ana" || c.Log.Nivel != "warn" || c.Integraciones.Procesos != "pm" {
		t.Fatalf("%+v %v", c, err)
	}
	if b, _ := os.ReadFile(f); string(b) != nuevo {
		t.Fatalf("el archivo cambió: %q", b)
	}
	if _, err := os.Stat(f + yamlmigra.SufijoRespaldo); err == nil {
		t.Fatal("no debía haber respaldo")
	}
}

func TestCargarMezclaMigraSoloLoAntiguo(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	mezcla := "host: pc\nperson: ana\nlisten: \"127.0.0.1:9811\"\nclosing: {modelo: haiku}\npermissions:\n  espera_s: 7\n  destructive: [x]\n"
	os.WriteFile(f, []byte(mezcla), 0o600)
	c, err := cargarPara("linux", "h", d)
	if err != nil || c.Persona != "ana" || c.Escuchar != "127.0.0.1:9811" || c.Cierre.Modelo != "haiku" || c.Permisos.EsperaS != 7 || len(c.Permisos.Destructivos) != 1 {
		t.Fatalf("%+v %v", c, err)
	}
	b, _ := os.ReadFile(f)
	txt := string(b)
	if !strings.Contains(txt, "listen:") || !strings.Contains(txt, "closing: {model: haiku}") || !strings.Contains(txt, "wait_s: 7") || strings.Contains(txt, "escuchar") || strings.Contains(txt, "espera_s") {
		t.Fatalf("%s", txt)
	}
	if _, err := os.Stat(f + yamlmigra.SufijoRespaldo); err != nil {
		t.Fatal("falta el respaldo")
	}
}

func TestParsearMigraEnMemoria(t *testing.T) {
	c, err := Parsear([]byte("host: x\npersona: ana\nlog: {nivel: error}\n"))
	if err != nil || c.Persona != "ana" || c.Log.Nivel != "error" {
		t.Fatalf("%+v %v", c, err)
	}
}
