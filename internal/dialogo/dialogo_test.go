package dialogo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type falso struct {
	salida string
	err    error
	script string
	espera chan struct{}
}

func (f *falso) Ejecutar(_ context.Context, script string) (string, error) {
	f.script = script
	if f.espera != nil {
		<-f.espera
	}
	return f.salida, f.err
}

func servicio(t *testing.T, f *falso) (*Servicio, string) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "mi proyecto"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Servicio{Ejecutor: f, Distro: "Ubuntu", Home: home}, home
}

func TestUNC(t *testing.T) {
	if g := UNC("Ubuntu", "/home/a/mi proyecto"); g != `\\wsl.localhost\Ubuntu\home\a\mi proyecto` {
		t.Fatal(g)
	}
}

func TestALinux(t *testing.T) {
	casos := []struct{ in, out string }{
		{`\\wsl.localhost\Ubuntu\home\a\mi proyecto`, "/home/a/mi proyecto"},
		{`\\wsl$\ubuntu\home\a\`, "/home/a"},
		{`\\WSL.LOCALHOST\UBUNTU\home\a`, "/home/a"},
		{`\\wsl.localhost\Ubuntu`, "/"},
	}
	for _, c := range casos {
		g, err := ALinux(c.in, "Ubuntu")
		if err != nil || g != c.out {
			t.Errorf("%q -> %q, %v", c.in, g, err)
		}
	}
	for _, mala := range []string{`C:\Users\a`, `\\wsl.localhost\Debian\home\a`, `\\servidor\share\x`} {
		if _, err := ALinux(mala, "Ubuntu"); !errors.Is(err, ErrRuta) {
			t.Errorf("%q debía ser ErrRuta: %v", mala, err)
		}
	}
	if _, err := ALinux(`C:\x`, "Ubuntu"); !strings.Contains(err.Error(), "home de Ubuntu") {
		t.Error(err)
	}
}

func TestElegir(t *testing.T) {
	f := &falso{}
	s, home := servicio(t, f)
	f.salida = `\\wsl.localhost\Ubuntu` + strings.ReplaceAll(filepath.Join(home, "mi proyecto"), "/", `\`) + "\r\n"
	ruta, canc, err := s.Elegir(context.Background(), filepath.Join(home, "mi proyecto", "no-existe"))
	if err != nil || canc || ruta != filepath.Join(home, "mi proyecto") {
		t.Fatalf("%q %v %v", ruta, canc, err)
	}
	// la inicial inexistente sube hasta su ancestro existente
	if !strings.Contains(f.script, strings.ReplaceAll(filepath.Join(home, "mi proyecto"), "/", `\`)) || strings.Contains(f.script, "no-existe") {
		t.Fatal("carpeta inicial mal armada")
	}
}

func TestElegirCancelado(t *testing.T) {
	s, _ := servicio(t, &falso{salida: " \r\n"})
	if _, c, err := s.Elegir(context.Background(), ""); !c || err != nil {
		t.Fatal(c, err)
	}
}

func TestElegirRutaMala(t *testing.T) {
	s, _ := servicio(t, &falso{salida: `C:\Users\a`})
	if _, _, err := s.Elegir(context.Background(), ""); !errors.Is(err, ErrRuta) {
		t.Fatal(err)
	}
	// distro correcta pero fuera del home
	s2, _ := servicio(t, &falso{salida: `\\wsl.localhost\Ubuntu\etc`})
	if _, _, err := s2.Elegir(context.Background(), ""); !errors.Is(err, ErrRuta) {
		t.Fatal(err)
	}
}

func TestElegirFalloYNoWSL(t *testing.T) {
	s, _ := servicio(t, &falso{err: errors.New("boom")})
	if _, _, err := s.Elegir(context.Background(), ""); !errors.Is(err, ErrSinDialogo) {
		t.Fatal(err)
	}
	s.Distro = ""
	if _, _, err := s.Elegir(context.Background(), ""); !errors.Is(err, ErrSinDialogo) {
		t.Fatal(err)
	}
}

func TestElegirOcupado(t *testing.T) {
	f := &falso{espera: make(chan struct{})}
	s, _ := servicio(t, f)
	hecho := make(chan struct{})
	go func() { _, _, _ = s.Elegir(context.Background(), ""); close(hecho) }()
	for i := 0; i < 1000 && s.mu.TryLock(); i++ { // espera a que el primero tome el candado
		s.mu.Unlock()
		runtime.Gosched()
	}
	if _, _, err := s.Elegir(context.Background(), ""); !errors.Is(err, ErrOcupado) {
		t.Fatal(err)
	}
	close(f.espera)
	<-hecho
}

func TestScriptEscapaYCodifica(t *testing.T) {
	sc := Script(`\\wsl.localhost\U\it's`, true)
	if !strings.Contains(sc, `it''s`) || !strings.Contains(sc, "$solo = $true") {
		t.Fatal("script mal armado")
	}
	if Codificar("a") != "YQA=" {
		t.Fatal(Codificar("a"))
	}
}

// Sanidad real (solo con AMNESIA_PS_REAL=1): compila la interop sin mostrar UI.
func TestCompilaEnPowershellReal(t *testing.T) {
	if os.Getenv("AMNESIA_PS_REAL") == "" {
		t.Skip("AMNESIA_PS_REAL no definido")
	}
	out, err := Powershell{}.Ejecutar(context.Background(), Script("", true))
	if err != nil || strings.TrimSpace(out) != "compilado" {
		t.Fatalf("%q %v", out, err)
	}
}

// En el daemon nativo de Windows (Nativo) el diálogo abre y devuelve rutas del
// propio sistema, sin UNC, y la raíz debe seguir dentro del home.
func TestElegirNativo(t *testing.T) {
	f := &falso{}
	s, home := servicio(t, f)
	s.Distro, s.Nativo = "", true
	f.salida = filepath.Join(home, "mi proyecto") + "\r\n"
	ruta, cancelado, err := s.Elegir(context.Background(), "")
	if err != nil || cancelado || ruta != filepath.Join(home, "mi proyecto") {
		t.Fatalf("nativo: %q %v %v", ruta, cancelado, err)
	}
	if strings.Contains(f.script, `\\wsl.localhost`) {
		t.Fatal("el nativo no abre en una ruta UNC")
	}
	f.salida = t.TempDir()
	if _, _, err := s.Elegir(context.Background(), ""); !errors.Is(err, ErrRuta) {
		t.Fatalf("fuera del home: %v", err)
	}
}

// ElegirUNC devuelve la ruta tal cual: traducirla es cosa de quien la pide.
func TestElegirUNC(t *testing.T) {
	f := &falso{salida: "\ufeff" + `\\wsl.localhost\Debian\home\b` + "\n"}
	s := &Servicio{Ejecutor: f}
	if r, c, err := s.ElegirUNC(context.Background(), `\\wsl.localhost\Debian\home\b`); err != nil || c || r != `\\wsl.localhost\Debian\home\b` {
		t.Fatalf("%q %v %v", r, c, err)
	}
	f.salida = ""
	if _, c, err := s.ElegirUNC(context.Background(), ""); err != nil || !c {
		t.Fatalf("cancelado: %v %v", c, err)
	}
}
