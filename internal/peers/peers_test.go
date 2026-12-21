package peers

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestValidar(t *testing.T) {
	casos := []struct {
		url string
		ok  bool
	}{
		{"http://127.0.0.1:9810", true},
		{"http://[::1]:9811", true},
		{"http://127.0.0.1", false},          // sin puerto
		{"http://192.168.1.5:9810", false},   // no loopback
		{"https://127.0.0.1:9810", false},    // solo http
		{"http://evil.com:9810", false},      // nombre, no IP
		{"http://u:p@127.0.0.1:9810", false}, // credenciales
		{"http://127.0.0.1:9810/x", false},   // con ruta
	}
	for _, c := range casos {
		err := Anuncio{Host: "otra-distro", URL: c.url}.Validar()
		if (err == nil) != c.ok {
			t.Errorf("%s: ok=%v err=%v", c.url, c.ok, err)
		}
	}
	if (Anuncio{Host: "../x", URL: "http://127.0.0.1:1"}).Validar() == nil {
		t.Error("host con barra aceptado")
	}
}

func TestEscribirLeer(t *testing.T) {
	dir := t.TempDir()
	a := Anuncio{Host: "otra-distro", URL: "http://127.0.0.1:9811", Distro: "Otra-Distro", Version: "v", PID: 1, Latido: time.Now().UTC()}
	if err := Escribir(dir, a); err != nil {
		t.Fatal(err)
	}
	// Anuncios hostiles o rotos se descartan.
	os.WriteFile(filepath.Join(dir, "malo.json"), []byte(`{"host":"malo","url":"http://10.0.0.1:80"}`), 0o600)
	os.WriteFile(filepath.Join(dir, "otro.json"), []byte(`{"host":"distinto","url":"http://127.0.0.1:80"}`), 0o600)
	os.WriteFile(filepath.Join(dir, "roto.json"), []byte(`{`), 0o600)
	got, avisos := Leer(dir)
	if len(got) != 1 || got[0].Host != a.Host || got[0].Distro != "Otra-Distro" {
		t.Fatalf("leído %+v", got)
	}
	if len(avisos) != 3 {
		t.Errorf("avisos = %v", avisos)
	}
	if got, _ := Leer(filepath.Join(dir, "no-existe")); got != nil {
		t.Error("dir inexistente debería dar nil")
	}
}

func TestAnunciarMarcaApagado(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	hecho := make(chan struct{})
	go func() {
		Anunciar(ctx, dir, Anuncio{Host: "h", URL: "http://127.0.0.1:1"}, time.Hour, nil, func(err error) { t.Error(err) })
		close(hecho)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if as, _ := Leer(dir); len(as) == 1 {
			if as[0].Apagado || as[0].Latido.IsZero() {
				t.Fatalf("primer anuncio %+v", as[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sin anuncio")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-hecho
	as, _ := Leer(dir)
	if len(as) != 1 || !as[0].Apagado {
		t.Fatalf("tras parar: %+v", as)
	}
}

func TestPerfilUnico(t *testing.T) {
	d := t.TempDir()
	for _, n := range []string{"Public", "Default", "All Users", "olgar"} {
		os.Mkdir(filepath.Join(d, n), 0o700)
	}
	os.WriteFile(filepath.Join(d, "desktop.ini"), nil, 0o600)
	if got := perfilUnico(d); got != filepath.Join(d, "olgar") {
		t.Fatalf("perfilUnico = %q", got)
	}
	os.Mkdir(filepath.Join(d, "otra"), 0o700)
	if got := perfilUnico(d); got != "" {
		t.Fatalf("con dos perfiles debería ser ambiguo: %q", got)
	}
}

// El orquestador de Windows y las distros comparten %USERPROFILE%\.amnesia\peers.
func TestDirWindows(t *testing.T) {
	sinHome := func() (string, error) { return "", os.ErrNotExist }
	if got, quiero := dirWindows(filepath.Join("C:", "Users", "ana"), sinHome), filepath.Join("C:", "Users", "ana", ".amnesia", "peers"); got != quiero {
		t.Errorf("con USERPROFILE: %q, quiero %q", got, quiero)
	}
	conHome := func() (string, error) { return filepath.Join("C:", "Users", "bea"), nil }
	if got, quiero := dirWindows("", conHome), filepath.Join("C:", "Users", "bea", ".amnesia", "peers"); got != quiero {
		t.Errorf("sin USERPROFILE: %q, quiero %q", got, quiero)
	}
	if got := dirWindows("", sinHome); got != "" {
		t.Errorf("sin perfil: %q, quiero vacío", got)
	}
}
