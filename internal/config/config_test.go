package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefectosSinFichero(t *testing.T) {
	t.Setenv("WSL_DISTRO_NAME", "Ubuntu-Trabajo")
	c, err := Cargar(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "ubuntu-trabajo" || c.Escuchar != "127.0.0.1:9810" || c.Log.Nivel != "info" || c.Cierre.Modelo != "haiku" {
		t.Fatalf("defectos inesperados: %+v", c)
	}
}

func TestCargarYaml(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "config.yaml"), []byte("host: x\nlisten: \"[::1]:1\"\nlog:\n  level: debug\n"), 0o600)
	c, err := Cargar(d)
	if err != nil || c.Host != "x" || c.Log.Nivel != "debug" || c.Cierre.Modelo != "haiku" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestLoopbackObligatorio(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	os.WriteFile(f, []byte("listen: \"0.0.0.0:9810\"\n"), 0o600)
	if _, err := Cargar(d); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("esperaba error de loopback, got %v", err)
	}
	os.WriteFile(f, []byte("listen: \"0.0.0.0:9810\"\nallow_network: true\n"), 0o600)
	if _, err := Cargar(d); err != nil {
		t.Fatal(err)
	}
}

func TestYamlRoto(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "config.yaml"), []byte("host: [\n"), 0o600)
	if _, err := Cargar(d); err == nil {
		t.Fatal("esperaba error")
	}
}

func TestRutas(t *testing.T) {
	r := Rutas("/h")
	if r.DB != "/h/amnesia.db" || r.Hub != "/h/hub" || r.Logs != "/h/logs" || r.Run != "/h/run" || r.Workspaces != "/h/workspaces" {
		t.Fatalf("%+v", r)
	}
}

func TestIntegracionesEnConfig(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	os.WriteFile(f, []byte(`integrations:
  processes: propio
  errors: { command: ./mi-errores.sh }
  secrets:
    load: { command: "doppler secrets download --no-file --format env", timeout_s: 60 }
    share: { provider: kip }
`), 0o600)
	c, err := Cargar(d)
	if err != nil {
		t.Fatal(err)
	}
	i := c.Integraciones
	if i.Procesos != "propio" || len(i.Errores.Comando) != 1 || len(i.Secretos.Cargar.Comando) != 6 || i.Secretos.Cargar.TimeoutS != 60 || i.Secretos.Compartir.Proveedor != "kip" {
		t.Fatalf("%+v", i)
	}
	// por defecto no hay nada configurado
	if c, err := Cargar(t.TempDir()); err != nil || c.Integraciones.Procesos != "" {
		t.Fatalf("%+v %v", c.Integraciones, err)
	}
}

func TestIntegracionesInvalidasEnConfig(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	for nombre, y := range map[string]string{
		"procesos":  "integrations:\n  processes: caddy\n",
		"proveedor": "integrations:\n  errors: { provider: kip }\n",
		"ambos":     "integrations:\n  errors: { provider: trapline, command: x }\n",
		"comillas":  "integrations:\n  errors: { command: \"a 'b\" }\n",
	} {
		os.WriteFile(f, []byte(y), 0o600)
		if _, err := Cargar(d); err == nil {
			t.Errorf("%s: esperaba error", nombre)
		}
	}
}

func TestSnapshotsEnConfig(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	c, err := Cargar(d)
	if err != nil || c.Snapshots.MaxPorEntorno != 0 || c.Snapshots.MaxMB != 0 {
		t.Fatalf("sin fichero los topes son cero (los de por defecto): %+v %v", c.Snapshots, err)
	}
	os.WriteFile(f, []byte("snapshots:\n  max_per_env: 3\n  max_mb: 512\n"), 0o600)
	if c, err = Cargar(d); err != nil || c.Snapshots.MaxPorEntorno != 3 || c.Snapshots.MaxMB != 512 {
		t.Fatalf("%+v %v", c.Snapshots, err)
	}
	os.WriteFile(f, []byte("snapshots:\n  max_mb: -1\n"), 0o600)
	if _, err := Cargar(d); err == nil || !strings.Contains(err.Error(), "snapshots") {
		t.Fatalf("un tope negativo es un error: %v", err)
	}
}

func TestIPRed(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	os.WriteFile(f, []byte("allow_network: true\nnetwork_ip: 192.168.1.20\n"), 0o600)
	c, err := Cargar(d)
	if err != nil || !c.PermitirRed || c.IPRed != "192.168.1.20" {
		t.Fatalf("%+v %v", c, err)
	}
	// Una IP concreta: nada que abra todas las interfaces ni texto que no es IP.
	// Y de red local: una IP pública abriría el listener a Internet.
	for _, malo := range []string{"0.0.0.0", "::", "mi-pc.local", "8.8.8.8", "203.0.113.9", "2001:4860:4860::8888"} {
		os.WriteFile(f, []byte("allow_network: true\nnetwork_ip: \""+malo+"\"\n"), 0o600)
		if _, err := Cargar(d); err == nil || !strings.Contains(err.Error(), "network_ip") {
			t.Errorf("network_ip %q debe rechazarse: %v", malo, err)
		}
	}
	// Las IP de red local de cualquier clase valen (incluida la de una VPN de malla).
	for _, bueno := range []string{"10.0.0.5", "172.16.3.4", "192.168.0.9", "169.254.1.1", "100.100.1.2", "127.0.0.1", "fd00::5"} {
		os.WriteFile(f, []byte("allow_network: true\nnetwork_ip: \""+bueno+"\"\n"), 0o600)
		if _, err := Cargar(d); err != nil {
			t.Errorf("network_ip %q debe aceptarse: %v", bueno, err)
		}
	}
	// Por defecto, sin fijar.
	if c, err := Cargar(t.TempDir()); err != nil || c.IPRed != "" || c.PermitirRed {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestSensorEnConfig(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	if c, err := Cargar(d); err != nil || c.Sensor.LargoS != 0 {
		t.Fatalf("sin fichero el umbral es cero (el de por defecto, 30 s): %+v %v", c.Sensor, err)
	}
	os.WriteFile(f, []byte("sensor:\n  length_s: 45\n"), 0o600)
	if c, err := Cargar(d); err != nil || c.Sensor.LargoS != 45 {
		t.Fatalf("%+v %v", c.Sensor, err)
	}
	os.WriteFile(f, []byte("sensor:\n  length_s: -1\n"), 0o600)
	if _, err := Cargar(d); err == nil || !strings.Contains(err.Error(), "sensor.length_s") {
		t.Fatalf("un umbral negativo es un error: %v", err)
	}
}

func TestCanalChannelsEnConfig(t *testing.T) {
	d := t.TempDir()
	if c, err := Cargar(d); err != nil || c.Canal.Channels {
		t.Fatalf("la entrega inmediata está apagada por defecto: %+v %v", c.Canal, err)
	}
	os.WriteFile(filepath.Join(d, "config.yaml"), []byte("channel:\n  channels: true\n"), 0o600)
	if c, err := Cargar(d); err != nil || !c.Canal.Channels {
		t.Fatalf("channel.channels: true se lee: %+v %v", c.Canal, err)
	}
}

func TestCanalEnConfig(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	if c, err := Cargar(d); err != nil || c.Canal != (Canal{}) {
		t.Fatalf("sin fichero el presupuesto es cero (el de por defecto: 6 por hora, 400 tokens): %+v %v", c.Canal, err)
	}
	os.WriteFile(f, []byte("channel:\n  max_per_hour: 3\n  max_tokens: 200\n"), 0o600)
	if c, err := Cargar(d); err != nil || c.Canal.MaxPorHora != 3 || c.Canal.MaxTokens != 200 {
		t.Fatalf("%+v %v", c.Canal, err)
	}
	for _, malo := range []string{"channel:\n  max_per_hour: -1\n", "channel:\n  max_tokens: -5\n"} {
		os.WriteFile(f, []byte(malo), 0o600)
		if _, err := Cargar(d); err == nil || !strings.Contains(err.Error(), "channel.max_per_hour") {
			t.Fatalf("un presupuesto negativo es un error: %q %v", malo, err)
		}
	}
}

func TestHilosArchivarDiasEnConfig(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	if c, err := Cargar(d); err != nil || c.Hilos.ArchivarDias != 0 {
		t.Fatalf("sin fichero es cero (el de por defecto, 14 días): %+v %v", c.Hilos, err)
	}
	os.WriteFile(f, []byte("threads:\n  archive_days: 30\n"), 0o600)
	if c, err := Cargar(d); err != nil || c.Hilos.ArchivarDias != 30 {
		t.Fatalf("%+v %v", c.Hilos, err)
	}
	os.WriteFile(f, []byte("threads:\n  archive_days: -1\n"), 0o600)
	if _, err := Cargar(d); err == nil || !strings.Contains(err.Error(), "threads.archive_days") {
		t.Fatalf("un plazo negativo es un error: %v", err)
	}
}

func TestPermisosEnConfig(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	c, err := Cargar(d)
	if err != nil || c.Permisos.Espera() != 60*time.Second || len(c.Permisos.Destructivos) != 0 {
		t.Fatalf("por defecto espera 60 s y los destructivos son los de por defecto (lista vacía aquí): %+v %v", c.Permisos, err)
	}
	casos := map[string]time.Duration{
		"permissions:\n  wait_s: 5\n":   5 * time.Second,
		"permissions:\n  wait_s: 600\n": 600 * time.Second,
		"permissions:\n  wait_s: -1\n":  0, // nunca esperar: el agente pregunta siempre en su terminal
		"permissions:\n  wait_s: 0\n":   60 * time.Second,
	}
	for y, quiero := range casos {
		os.WriteFile(f, []byte(y), 0o600)
		if c, err := Cargar(d); err != nil || c.Permisos.Espera() != quiero {
			t.Errorf("%q: espera %v, quiero %v (%v)", y, c.Permisos.Espera(), quiero, err)
		}
	}
	os.WriteFile(f, []byte("permissions:\n  destructive: [kubectl delete, terraform destroy]\n"), 0o600)
	if c, err := Cargar(d); err != nil || len(c.Permisos.Destructivos) != 2 || c.Permisos.Destructivos[0] != "kubectl delete" {
		t.Fatalf("destructivos propios: %+v %v", c.Permisos, err)
	}
	for _, malo := range []string{
		"permissions:\n  wait_s: -2\n",
		"permissions:\n  wait_s: 601\n",
		"permissions:\n  destructive: [\"\"]\n",
	} {
		os.WriteFile(f, []byte(malo), 0o600)
		if _, err := Cargar(d); err == nil || !strings.Contains(err.Error(), "permissions.") {
			t.Errorf("%q debe ser un error de permissions: %v", malo, err)
		}
	}
}

// En Windows el daemon es el orquestador por defecto; en Linux y macOS no.
func TestOrquestadorPorDefectoSoloEnWindows(t *testing.T) {
	for goos, quiero := range map[string]bool{"windows": true, "linux": false, "darwin": false} {
		c, err := cargarPara(goos, "h", t.TempDir())
		if err != nil || c.Peers.Orquestador != quiero {
			t.Errorf("%s: orquestador=%v (quiero %v) %v", goos, c.Peers.Orquestador, quiero, err)
		}
	}
}

// Un archivo que no habla de peers deja el valor por defecto; uno que dice
// `orchestrator: false` apaga el de Windows, y `true` enciende el de Linux.
func TestOrquestadorLaConfigManda(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.yaml")
	casos := []struct {
		yaml, goos string
		quiero     bool
	}{
		{"host: x\n", "windows", true},
		{"host: x\npeers:\n  dir: \"-\"\n", "windows", true},
		{"host: x\npeers:\n  orchestrator: false\n", "windows", false},
		{"host: x\npeers:\n  orchestrator: true\n", "linux", true},
		{"host: x\n", "linux", false},
	}
	for _, c := range casos {
		os.WriteFile(f, []byte(c.yaml), 0o600)
		cfg, err := cargarPara(c.goos, "h", d)
		if err != nil || cfg.Peers.Orquestador != c.quiero {
			t.Errorf("%q en %s: orquestador=%v (quiero %v) %v", c.yaml, c.goos, cfg.Peers.Orquestador, c.quiero, err)
		}
	}
}

// El nombre de la máquina en Windows (mayúsculas, a veces con espacios o guiones
// bajos) se vuelve un host que un anuncio de peer admite; en Linux queda como está.
func TestHostDeWindowsEsValidoParaUnAnuncio(t *testing.T) {
	for _, c := range []struct{ goos, distro, maquina, quiero string }{
		{"windows", "", "DESKTOP-AB12CD", "desktop-ab12cd"},
		{"windows", "", "Mi PC", "mi-pc"},
		{"windows", "", "__X", "x"},
		{"windows", "", "", "local"},
		{"windows", "", strings.Repeat("A", 80), strings.Repeat("a", 63)},
		{"linux", "", "MiLaptop", "MiLaptop"},
		{"linux", "", "", "local"},
		{"linux", "Debian", "otra", "debian"},
		{"windows", "Debian", "otra", "debian"},
	} {
		if got := hostDe(c.goos, c.distro, c.maquina); got != c.quiero {
			t.Errorf("hostDe(%s, %q, %q) = %q, quiero %q", c.goos, c.distro, c.maquina, got, c.quiero)
		}
	}
}
