package distros

import (
	"context"
	"encoding/binary"
	"errors"
	"github.com/antoniojosev/amnesia/internal/distros/incrustado"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

func utf16le(s string) []byte {
	b := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(s)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return b
}

func TestParsearLista(t *testing.T) {
	b := utf16le("  NAME              STATE           VERSION\r\n* Ubuntu-24.04      Running         2\r\n  docker-desktop    Running         2\r\n  Debian-Trabajo    Stopped         2\r\n")
	got := ParsearLista(b)
	if len(got) != 2 || got[0] != (Distro{Nombre: "Ubuntu-24.04", Estado: "Running", Version: 2}) || got[1].Nombre != "Debian-Trabajo" || got[1].Estado != "Stopped" {
		t.Fatalf("got %+v", got)
	}
	if len(ParsearLista(nil)) != 0 {
		t.Fatal("vacío")
	}
}

type llamada struct {
	args  []string
	stdin string
}

type falso struct {
	llamadas []llamada
	systemd  string
	config   string
	uname    string
	// sinAmnesia hace fallar la comprobación de que amnesia está instalado.
	sinAmnesia bool
	// unameFalla hace fallar `uname -m` (wsl.exe sin respuesta, p. ej.).
	unameFalla bool
}

func (f *falso) Run(_ context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	var in string
	if stdin != nil {
		b, _ := io.ReadAll(stdin)
		in = string(b)
	}
	f.llamadas = append(f.llamadas, llamada{args, in})
	j := strings.Join(args, " ")
	switch {
	case j == "-l -v":
		return utf16le("  NAME  STATE  VERSION\r\n* Ubuntu-24.04 Running 2\r\n  Debian Stopped 2\r\n  docker-desktop Running 2\r\n"), nil
	case strings.Contains(j, "is-system-running"):
		return []byte(f.systemd), nil
	case strings.Contains(j, "cat ~/.amnesia/config.yaml"):
		return []byte(f.config), nil
	case strings.HasSuffix(j, "uname -m"):
		if f.unameFalla {
			return nil, errors.New("exit status 1: no responde")
		}
		return []byte(f.uname), nil
	case strings.HasSuffix(j, "command -v amnesia") && f.sinAmnesia:
		return nil, errors.New("exit status 1")
	}
	return nil, nil
}

func nuevo(f *falso) *Servicio {
	return &Servicio{
		Runner: f, Persona: "ana",
		Conocidos: func() []Conocido {
			return []Conocido{{Host: "ubuntu-24.04", Distro: "Ubuntu-24.04", Puerto: 9810}, {Host: "x", Puerto: 9812}}
		},
		Binario:     func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("BIN")), nil },
		PuertoLibre: func(p int) bool { return p != 9813 },
	}
}

func TestListarMarcaAmnesia(t *testing.T) {
	ds, err := nuevo(&falso{}).Listar(context.Background())
	if err != nil || len(ds) != 2 || !ds[0].Amnesia || ds[0].Host != "ubuntu-24.04" || ds[1].Amnesia {
		t.Fatalf("%+v %v", ds, err)
	}
}

func TestInstalarRechaza(t *testing.T) {
	s := nuevo(&falso{})
	for _, n := range []string{"docker-desktop", "Nada", ""} {
		if _, err := s.Instalar(context.Background(), n); err == nil {
			t.Errorf("%q debió fallar", n)
		}
	}
}

func TestInstalarSystemd(t *testing.T) {
	f := &falso{systemd: "running\n"}
	r, err := nuevo(f).Instalar(context.Background(), "Debian")
	if err != nil || r.Host != "debian" || r.Puerto != 9814 { // 9812 conocido, 9813 ocupado
		t.Fatalf("%+v %v", r, err)
	}
	var bin, cfg, arr bool
	for _, l := range f.llamadas {
		j := strings.Join(l.args, " ")
		if l.stdin == "BIN" && strings.Contains(j, "--exec sh -c") {
			bin = true
		}
		if strings.Contains(l.stdin, "listen: 127.0.0.1:9814") && strings.Contains(l.stdin, "orchestrator: false") && strings.Contains(l.stdin, "person: ana") {
			cfg = true
		}
		if strings.Contains(j, "--exec bash -lc") && strings.Contains(j, "systemctl --user restart amnesia.service") {
			arr = true
		}
	}
	if !bin || !cfg || !arr {
		t.Fatalf("bin=%v cfg=%v arr=%v %+v", bin, cfg, arr, f.llamadas)
	}
}

func TestInstalarSinSystemdYConfigExistente(t *testing.T) {
	f := &falso{systemd: "offline", config: "host: deb\nlisten: 127.0.0.1:9900\n"}
	r, err := nuevo(f).Instalar(context.Background(), "Debian")
	if err != nil || r.Host != "deb" || r.Puerto != 9900 {
		t.Fatalf("%+v %v", r, err)
	}
	var setsid bool
	for _, l := range f.llamadas {
		if strings.Contains(l.stdin, "listen") {
			t.Fatal("no debe reescribir la config")
		}
		setsid = setsid || strings.Contains(strings.Join(l.args, " "), "setsid -f amnesia serve")
	}
	if !setsid {
		t.Fatal("falta setsid")
	}
}

func hay(f *falso, trozos ...string) bool {
	for _, l := range f.llamadas {
		j := strings.Join(l.args, " ")
		ok := true
		for _, t := range trozos {
			ok = ok && strings.Contains(j, t)
		}
		if ok {
			return true
		}
	}
	return false
}

func TestDespertar(t *testing.T) {
	f := &falso{}
	if err := nuevo(f).Despertar(context.Background(), "Debian"); err != nil {
		t.Fatal(err)
	}
	if !hay(f, "-d Debian --exec true") {
		t.Fatalf("no lo despertó: %+v", f.llamadas)
	}
}

// A wsl.exe solo llega el nombre de una distro que existe: «--unregister», una
// distro que no está o docker-desktop no se pasan nunca como valor de -d.
func TestDespertarRechazaLoQueNoEsUnaDistro(t *testing.T) {
	for _, n := range []string{"", "--unregister", "-d", "Nada", "docker-desktop"} {
		f := &falso{}
		err := nuevo(f).Despertar(context.Background(), n)
		if !errors.Is(err, ErrDistro) {
			t.Errorf("%q: %v, quiero ErrDistro", n, err)
		}
		for _, l := range f.llamadas {
			if strings.Join(l.args, " ") != "-l -v" {
				t.Errorf("%q llegó a wsl.exe: %v", n, l.args)
			}
		}
	}
}

// La distro en la que corre el daemon no se instala ni se reinicia desde sí misma.
func TestNoSeTocaLaDistroPropia(t *testing.T) {
	f := &falso{systemd: "running"}
	s := nuevo(f)
	s.Propia = "ubuntu-24.04"
	for nombre, op := range map[string]func() error{
		"instalar":  func() error { _, err := s.Instalar(context.Background(), "Ubuntu-24.04"); return err },
		"reiniciar": func() error { return s.Reiniciar(context.Background(), "Ubuntu-24.04") },
		"despertar": func() error { return s.Despertar(context.Background(), "Ubuntu-24.04") },
	} {
		if err := op(); !errors.Is(err, ErrDistro) {
			t.Errorf("%s: %v, quiero ErrDistro", nombre, err)
		}
	}
	if hay(f, "--exec") {
		t.Fatalf("tocó la distro propia: %+v", f.llamadas)
	}
}

// Instalar sobre un daemon activo lo REINICIA: «enable --now» no hace nada con un
// servicio ya activo y se quedaría con el binario viejo en memoria.
func TestInstalarReiniciaElServicioNoSoloLoActiva(t *testing.T) {
	f := &falso{systemd: "running\n"}
	if _, err := nuevo(f).Instalar(context.Background(), "Debian"); err != nil {
		t.Fatal(err)
	}
	if hay(f, "enable --now") {
		t.Fatalf("usa enable --now, que no reinicia un daemon activo: %+v", f.llamadas)
	}
	if !hay(f, "bash -lc", "systemctl --user restart amnesia.service") {
		t.Fatalf("no reinicia el servicio: %+v", f.llamadas)
	}
	// Y el reinicio va después de copiar el binario (si no, reiniciaría el viejo).
	var copia, reinicio = -1, -1
	for i, l := range f.llamadas {
		j := strings.Join(l.args, " ")
		if l.stdin == "BIN" {
			copia = i
		}
		if strings.Contains(j, "restart amnesia.service") {
			reinicio = i
		}
	}
	if copia < 0 || reinicio < copia {
		t.Fatalf("copia en %d, reinicio en %d", copia, reinicio)
	}
}

func TestInstalarDespiertaLaDistroYDiceSiActualizo(t *testing.T) {
	f := &falso{systemd: "running", sinAmnesia: true}
	s := nuevo(f)
	r, err := s.Instalar(context.Background(), "Debian") // sin amnesia conocido ni instalado
	if err != nil || r.Actualizada {
		t.Fatalf("instalación nueva: %+v %v", r, err)
	}
	if !hay(f, "-d Debian --exec true") {
		t.Fatal("no despertó la distro antes de instalar")
	}
	r, err = s.Instalar(context.Background(), "Ubuntu-24.04") // amnesia ya conocido
	if err != nil || !r.Actualizada || r.Host != "ubuntu-24.04" {
		t.Fatalf("actualización: %+v %v", r, err)
	}
}

// Una distro con amnesia instalado pero dormida (sin anuncio fresco entre los
// Conocidos) también es una actualización: se comprueba en la propia distro, y
// antes de copiar el binario, que es lo que lo crea.
func TestInstalarSobreAmnesiaInstaladoPeroNoConocidoEsActualizacion(t *testing.T) {
	f := &falso{systemd: "running"} // «command -v amnesia» acierta; Debian no está en los Conocidos
	r, err := nuevo(f).Instalar(context.Background(), "Debian")
	if err != nil || !r.Actualizada {
		t.Fatalf("%+v %v", r, err)
	}
	var mira, copia = -1, -1
	for i, l := range f.llamadas {
		if strings.HasSuffix(strings.Join(l.args, " "), scriptHayAmnesia) && mira < 0 {
			mira = i
		}
		if l.stdin == "BIN" {
			copia = i
		}
	}
	if mira < 0 || copia < 0 || mira > copia {
		t.Fatalf("la comprobación (%d) debe ir antes de la copia (%d): %+v", mira, copia, f.llamadas)
	}
}

// La config que la distro ya tiene puede escuchar en el puerto de otro host: el
// 9810 del orquestador de Windows, en el caso típico de una distro con un amnesia
// anterior. Instalar lo rechaza con el arreglo y sin tocar nada de la distro.
func TestInstalarRechazaUnaConfigQueChocaConElPuertoDelOrquestador(t *testing.T) {
	f := &falso{systemd: "running", config: "host: debian\nlisten: 127.0.0.1:9810\npeers:\n  orquestador: true\n"}
	s := nuevo(f)
	s.Conocidos = func() []Conocido {
		return []Conocido{{Host: "win-pc", Puerto: 9810}, {Host: "otro", Distro: "Otro", Puerto: 9812}}
	}
	_, err := s.Instalar(context.Background(), "Debian")
	if !errors.Is(err, ErrDistro) {
		t.Fatalf("quiero ErrDistro: %v", err)
	}
	for _, quiero := range []string{"9810", "win-pc", "listen", "127.0.0.1:9814"} {
		if !strings.Contains(err.Error(), quiero) {
			t.Errorf("el error no dice %q: %v", quiero, err)
		}
	}
	if hay(f, "mkdir -p") || hay(f, "restart") || hay(f, "setsid") {
		t.Fatalf("tocó la distro antes de rechazar: %+v", f.llamadas)
	}
	for _, l := range f.llamadas {
		if l.stdin != "" {
			t.Fatalf("escribió algo en la distro: %+v", l)
		}
	}
}

// Su propio anuncio (mismo host, o la misma distro) no es un choque: reinstalar
// sobre una distro que ya escucha en 9900 y se anuncia ahí sigue funcionando.
func TestInstalarConservaElPuertoDeLaPropiaDistro(t *testing.T) {
	f := &falso{systemd: "running", config: "host: deb\nlisten: 127.0.0.1:9900\n"}
	s := nuevo(f)
	s.Conocidos = func() []Conocido {
		return []Conocido{{Host: "win-pc", Puerto: 9810}, {Host: "deb", Distro: "Debian", Puerto: 9900}}
	}
	if r, err := s.Instalar(context.Background(), "Debian"); err != nil || r.Puerto != 9900 || !r.Actualizada {
		t.Fatalf("%+v %v", r, err)
	}
}

// Si `uname -m` falla no se adivina la arquitectura: se copiaría un binario que
// puede no ser el de la distro. Nada se toca.
func TestInstalarSiUnameFallaNoCopiaNada(t *testing.T) {
	f := &falso{systemd: "running", unameFalla: true}
	var abierto bool
	s := nuevo(f)
	s.Binario = func(string) (io.ReadCloser, error) {
		abierto = true
		return io.NopCloser(strings.NewReader("BIN")), nil
	}
	_, err := s.Instalar(context.Background(), "Debian")
	if err == nil || !strings.Contains(err.Error(), "arquitectura") || !strings.Contains(err.Error(), "no responde") {
		t.Fatalf("%v", err)
	}
	if abierto || hay(f, "mkdir -p") || hay(f, "restart") {
		t.Fatalf("siguió adelante sin saber la arquitectura: %+v", f.llamadas)
	}
}

func TestArchPorDefecto(t *testing.T) {
	for _, c := range []struct{ arch, goarch, quiero string }{
		{"arm64", "amd64", "arm64"}, {"amd64", "arm64", "amd64"},
		{"", "arm64", "arm64"}, {"", "amd64", "amd64"}, {"", "386", "amd64"},
	} {
		if got := archPorDefecto(c.arch, c.goarch); got != c.quiero {
			t.Errorf("archPorDefecto(%q, %q) = %q, quiero %q", c.arch, c.goarch, got, c.quiero)
		}
	}
}

// Un daemon de Windows ARM que no sabe la arquitectura de la distro busca el
// binario arm64, no un amd64 fijo.
func TestAbrirBinarioSinArquitecturaUsaLaDelDaemon(t *testing.T) {
	dir := t.TempDir()
	elfFalso(t, filepath.Join(dir, "amnesia-linux-amd64"), 0x3E)
	elfFalso(t, filepath.Join(dir, "amnesia-linux-arm64"), 0xB7)
	exe := func() (string, error) { return filepath.Join(dir, "amnesia.exe"), nil }
	sinEnv := func(string) string { return "" }
	r, err := abrirBinarioPorDefecto("", "windows", "arm64", exe, []string{dir}, sinEnv, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if f, ok := r.(*os.File); !ok || filepath.Base(f.Name()) != "amnesia-linux-arm64" {
		t.Fatalf("abrió %v", r)
	}
	r2, err := abrirBinarioPorDefecto("", "windows", "amd64", exe, []string{dir}, sinEnv, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if f, ok := r2.(*os.File); !ok || filepath.Base(f.Name()) != "amnesia-linux-amd64" {
		t.Fatalf("abrió %v", r2)
	}
}

func TestReiniciarConSystemd(t *testing.T) {
	f := &falso{systemd: "running"}
	if err := nuevo(f).Reiniciar(context.Background(), "Ubuntu-24.04"); err != nil {
		t.Fatal(err)
	}
	if !hay(f, "-d Ubuntu-24.04 --exec true") || !hay(f, "bash -lc", "systemctl --user restart amnesia.service") {
		t.Fatalf("%+v", f.llamadas)
	}
	for _, l := range f.llamadas {
		if l.stdin != "" {
			t.Errorf("reiniciar no copia nada: %+v", l)
		}
	}
}

// Sin systemd se para el daemon que hubiera y se lanza el nuevo: `amnesia serve`
// no desplaza a uno activo.
func TestReiniciarSinSystemdParaYRelanza(t *testing.T) {
	f := &falso{systemd: "offline"}
	if err := nuevo(f).Reiniciar(context.Background(), "Ubuntu-24.04"); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, l := range f.llamadas {
		if j := strings.Join(l.args, " "); strings.Contains(j, "setsid -f amnesia serve") {
			script = j
		}
	}
	if script == "" {
		t.Fatalf("no relanzó: %+v", f.llamadas)
	}
	if i, k := strings.Index(script, "pkill"), strings.Index(script, "setsid"); i < 0 || i > k {
		t.Fatalf("debe parar el daemon viejo antes de lanzar el nuevo: %s", script)
	}
}

func TestReiniciarSinAmnesiaInstalado(t *testing.T) {
	f := &falso{systemd: "running", sinAmnesia: true}
	err := nuevo(f).Reiniciar(context.Background(), "Debian")
	if !errors.Is(err, ErrDistro) || !strings.Contains(err.Error(), "no está instalado") {
		t.Fatalf("%v", err)
	}
	if hay(f, "restart") || hay(f, "setsid") {
		t.Fatalf("reinició sin tener qué: %+v", f.llamadas)
	}
}

// Los scripts viajan en la línea de comandos de wsl.exe: en Windows cada comilla
// doble es un escape que perder, así que ninguno las lleva.
func TestLosScriptsDeLaDistroNoLlevanComillasDobles(t *testing.T) {
	for n, sc := range map[string]string{
		"binario": scriptBinario, "leerCfg": scriptLeerCfg, "escrCfg": scriptEscrCfg,
		"hayAmnesia": scriptHayAmnesia, "systemd": scriptSystemd, "setsid": scriptSetsid,
	} {
		if strings.ContainsAny(sc, "\"%\n") {
			t.Errorf("%s lleva una comilla doble, un %% o un salto de línea: %s", n, sc)
		}
	}
	f := &falso{systemd: "running"}
	if _, err := nuevo(f).Instalar(context.Background(), "Debian"); err != nil {
		t.Fatal(err)
	}
	for _, l := range f.llamadas {
		for _, a := range l.args {
			if strings.Contains(a, `"`) {
				t.Errorf("argumento con comillas dobles: %s", a)
			}
		}
	}
}

func TestInstalarEligeElBinarioDeLaArquitecturaDeLaDistro(t *testing.T) {
	for uname, quiero := range map[string]string{"x86_64\n": "amd64", "aarch64\n": "arm64", "": ""} {
		f := &falso{systemd: "running", uname: uname}
		s := nuevo(f)
		var pedida = "?"
		s.Binario = func(arch string) (io.ReadCloser, error) {
			pedida = arch
			return io.NopCloser(strings.NewReader("BIN")), nil
		}
		if _, err := s.Instalar(context.Background(), "Debian"); err != nil {
			t.Fatal(err)
		}
		if pedida != quiero {
			t.Errorf("uname %q: binario para %q, quiero %q", uname, pedida, quiero)
		}
	}
	// Una arquitectura sin binario falla antes de copiar nada.
	f := &falso{systemd: "running", uname: "riscv64\n"}
	if _, err := nuevo(f).Instalar(context.Background(), "Debian"); !errors.Is(err, ErrDistro) {
		t.Fatalf("riscv64: %v", err)
	}
	if hay(f, "mkdir -p") {
		t.Fatal("copió algo con una arquitectura no soportada")
	}
}

func TestInstalarSinBinarioParaLinuxFallaSinTocarLaDistro(t *testing.T) {
	f := &falso{systemd: "running"}
	s := nuevo(f)
	s.Binario = func(string) (io.ReadCloser, error) { return nil, ErrBinario }
	if _, err := s.Instalar(context.Background(), "Debian"); !errors.Is(err, ErrBinario) {
		t.Fatalf("%v", err)
	}
	if hay(f, "mkdir -p") || hay(f, "restart") {
		t.Fatalf("tocó la distro sin binario: %+v", f.llamadas)
	}
}

// elfFalso escribe un archivo con la cabecera de un ELF de 64 bits (e_machine = maquina).
func elfFalso(t *testing.T, ruta string, maquina uint16) {
	t.Helper()
	cab := make([]byte, 64)
	copy(cab, "\x7fELF")
	cab[4] = 2
	binary.LittleEndian.PutUint16(cab[18:], maquina)
	if err := os.WriteFile(ruta, append(cab, "resto"...), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestBuscarBinarioLinux(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	// Un amnesia.exe con el nombre correcto NO vale: no es un ELF.
	if err := os.WriteFile(filepath.Join(d1, "amnesia-linux-amd64"), append([]byte("MZ"), make([]byte, 64)...), 0o755); err != nil {
		t.Fatal(err)
	}
	elfFalso(t, filepath.Join(d2, "amnesia-linux-amd64"), 0x3E)
	elfFalso(t, filepath.Join(d2, "amnesia-linux-arm64"), 0xB7)

	got, err := BuscarBinarioLinux("amd64", []string{"", d1, d2})
	if err != nil || got != filepath.Join(d2, "amnesia-linux-amd64") {
		t.Fatalf("amd64: %q %v", got, err)
	}
	if got, err := BuscarBinarioLinux("", []string{d2}); err != nil || !strings.HasSuffix(got, "amnesia-linux-"+archPorDefecto("", runtime.GOARCH)) {
		t.Fatalf("sin arquitectura = la del daemon: %q %v", got, err)
	}
	if got, err := BuscarBinarioLinux("arm64", []string{d2}); err != nil || !strings.HasSuffix(got, "amnesia-linux-arm64") {
		t.Fatalf("arm64: %q %v", got, err)
	}
	// Un ELF de otra arquitectura con el nombre de esta no vale.
	elfFalso(t, filepath.Join(d1, "amnesia-linux-arm64"), 0x3E)
	if _, err := BuscarBinarioLinux("arm64", []string{d1}); !errors.Is(err, ErrBinario) {
		t.Fatalf("arm64 con ELF de amd64: %v", err)
	}
	// Ni uno sin la marca ELF aunque su campo de máquina diga amd64, ni uno de 32 bits.
	falsos := t.TempDir()
	elfFalso(t, filepath.Join(falsos, "amnesia-linux-amd64"), 0x3E)
	b, _ := os.ReadFile(filepath.Join(falsos, "amnesia-linux-amd64"))
	b[0] = 'M'
	os.WriteFile(filepath.Join(falsos, "amnesia-linux-amd64"), b, 0o755)
	if _, err := BuscarBinarioLinux("amd64", []string{falsos}); !errors.Is(err, ErrBinario) {
		t.Fatalf("sin marca ELF: %v", err)
	}
	b[0], b[4] = 0x7f, 1
	os.WriteFile(filepath.Join(falsos, "amnesia-linux-amd64"), b, 0o755)
	if _, err := BuscarBinarioLinux("amd64", []string{falsos}); !errors.Is(err, ErrBinario) {
		t.Fatalf("ELF de 32 bits: %v", err)
	}
	_, err = BuscarBinarioLinux("amd64", []string{t.TempDir()})
	if !errors.Is(err, ErrBinario) || !strings.Contains(err.Error(), "amnesia-linux-amd64") || !strings.Contains(err.Error(), EnvBinarioLinux) {
		t.Fatalf("el error debe decir qué poner y dónde: %v", err)
	}
}

func TestAbrirBinarioPorDefecto(t *testing.T) {
	dir := t.TempDir()
	elfFalso(t, filepath.Join(dir, "amnesia-linux-amd64"), 0x3E)
	exe := filepath.Join(dir, "amnesia-propio")
	elfFalso(t, exe, 0x3E)
	sinEnv := func(string) string { return "" }
	propio := func() (string, error) { return exe, nil }
	leer := func(r io.ReadCloser, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		b, _ := io.ReadAll(r)
		return string(b)
	}

	// En Linux con la misma arquitectura se copia el propio ejecutable.
	if got := leer(abrirBinarioPorDefecto("amd64", "linux", "amd64", propio, nil, sinEnv, nil)); !strings.HasSuffix(got, "resto") {
		t.Errorf("linux misma arquitectura: %q", got)
	}
	// En Windows el propio ejecutable es un .exe: se busca el de Linux junto a él.
	exeWindows := func() (string, error) { return filepath.Join(dir, "amnesia.exe"), nil }
	os.WriteFile(filepath.Join(dir, "amnesia.exe"), append([]byte("MZ"), make([]byte, 64)...), 0o755)
	if got := leer(abrirBinarioPorDefecto("amd64", "windows", "amd64", exeWindows, []string{dir}, sinEnv, nil)); !strings.HasSuffix(got, "resto") {
		t.Errorf("windows: %q", got)
	}
	// Con otra arquitectura que el daemon también se busca.
	if _, err := abrirBinarioPorDefecto("arm64", "linux", "amd64", propio, []string{dir}, sinEnv, nil); !errors.Is(err, ErrBinario) {
		t.Errorf("linux amd64 a una distro arm64 sin binario arm64: %v", err)
	}
	// La variable manda, pero solo con un ELF de la arquitectura.
	conEnv := func(v string) func(string) string {
		return func(k string) string {
			if k == EnvBinarioLinux {
				return v
			}
			return ""
		}
	}
	if got := leer(abrirBinarioPorDefecto("amd64", "windows", "amd64", exeWindows, nil, conEnv(exe), nil)); !strings.HasSuffix(got, "resto") {
		t.Errorf("con variable: %q", got)
	}
	if _, err := abrirBinarioPorDefecto("amd64", "windows", "amd64", exeWindows, nil, conEnv(filepath.Join(dir, "amnesia.exe")), nil); !errors.Is(err, ErrBinario) {
		t.Errorf("la variable apunta al .exe: %v", err)
	}
}

func TestRutaWSL(t *testing.T) {
	no := func(string) (string, error) { return "", errors.New("no está") }
	si := func(string) (string, error) { return "/algun/sitio/wsl.exe", nil }
	vacio := func(string) string { return "" }
	if got := rutaWSL("linux", si, vacio); got != "/algun/sitio/wsl.exe" {
		t.Errorf("en el PATH: %q", got)
	}
	if got := rutaWSL("linux", no, vacio); got != "/mnt/c/Windows/System32/wsl.exe" {
		t.Errorf("desde una distro: %q", got)
	}
	if got := rutaWSL("windows", no, func(k string) string {
		if k == "SystemRoot" {
			return `D:\WINDOWS`
		}
		return ""
	}); got != `D:\WINDOWS\System32\wsl.exe` {
		t.Errorf("windows: %q", got)
	}
	if got := rutaWSL("windows", no, vacio); got != `C:\Windows\System32\wsl.exe` {
		t.Errorf("windows sin SystemRoot: %q", got)
	}
	hay := func(string) bool { return true }
	no2 := func(string) bool { return false }
	if dirDeTrabajoWSL("linux", hay) != "/mnt/c" || dirDeTrabajoWSL("windows", hay) != "" || dirDeTrabajoWSL("linux", no2) != "" {
		t.Error("directorio de trabajo")
	}
}

// Sin AMNESIA_LINUX_BINARY ni amnesia-linux-<arch> en las carpetas, un daemon de
// Windows usa el binario que lleva dentro; si tampoco hay, el error sigue siendo
// ErrBinario y dice dónde ponerlo.
func TestAbrirBinarioIncrustado(t *testing.T) {
	exeWindows := func() (string, error) { return `C:\amnesia\amnesia.exe`, nil }
	sinEnv := func(string) string { return "" }
	dentro := func(arch string) (io.ReadCloser, error) {
		if arch != "amd64" {
			return nil, incrustado.ErrNoIncrustado
		}
		return io.NopCloser(strings.NewReader("ELF-dentro")), nil
	}
	r, err := abrirBinarioPorDefecto("amd64", "windows", "amd64", exeWindows, []string{t.TempDir()}, sinEnv, dentro)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "ELF-dentro" {
		t.Errorf("leí %q, quiero el incrustado", b)
	}
	if _, err := abrirBinarioPorDefecto("arm64", "windows", "amd64", exeWindows, nil, sinEnv, dentro); !errors.Is(err, ErrBinario) {
		t.Errorf("arm64 sin incrustado: %v, quiero ErrBinario", err)
	}
	// Un archivo al lado manda sobre el incrustado.
	dir := t.TempDir()
	elfFalso(t, filepath.Join(dir, "amnesia-linux-amd64"), 0x3E)
	r2, err := abrirBinarioPorDefecto("amd64", "windows", "amd64", exeWindows, []string{dir}, sinEnv, dentro)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if f, ok := r2.(*os.File); !ok || filepath.Base(f.Name()) != "amnesia-linux-amd64" {
		t.Errorf("con archivo al lado se abrió %T", r2)
	}
	// Un incrustado corrupto no se copia: error distinto de ErrNoIncrustado.
	roto := func(string) (io.ReadCloser, error) { return nil, errors.New("corrupto") }
	if _, err := abrirBinarioPorDefecto("amd64", "windows", "amd64", exeWindows, nil, sinEnv, roto); err == nil || !strings.Contains(err.Error(), "corrupto") {
		t.Errorf("incrustado corrupto: %v", err)
	}
}
