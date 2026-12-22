package actualizacion

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// guion es un «binario» que responde a `version` como el de verdad.
func guion(version string) []byte { return []byte("#!/bin/sh\necho " + version + "\n") }

func tgz(t *testing.T, ruta string, datos []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		nombre string
		datos  []byte
	}{{"amnesia-linux-amd64/LICENSE", []byte("AGPL")}, {ruta, datos}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.nombre, Mode: 0o755, Size: int64(len(f.datos)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write(f.datos)
	}
	tw.Close()
	gz.Close()
	return b.Bytes()
}

func suma(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// releaseFalsa sirve /latest, /tags/<tag> y los archivos de una release.
type releaseFalsa struct {
	tag      string
	archivos map[string][]byte
	sumas    string // si vacío, se calculan
}

func (f releaseFalsa) servir(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/releases/latest" || r.URL.Path == "/releases/tags/"+f.tag:
			var assets []map[string]string
			for n := range f.archivos {
				assets = append(assets, map[string]string{"name": n, "browser_download_url": srv.URL + "/dl/" + n})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": f.tag, "html_url": "https://github.com/x", "assets": assets})
		case strings.HasPrefix(r.URL.Path, "/dl/"):
			b, ok := f.archivos[strings.TrimPrefix(r.URL.Path, "/dl/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func nuevaRelease(t *testing.T, tag string, binario []byte) releaseFalsa {
	t.Helper()
	archivo := tgz(t, "amnesia-linux-amd64/amnesia", binario)
	exe := []byte("MZ windows")
	return releaseFalsa{tag: tag, archivos: map[string][]byte{
		"amnesia-linux-amd64.tar.gz": archivo,
		"amnesia-windows-amd64.exe":  exe,
		"SHA256SUMS":                 []byte(fmt.Sprintf("%s  amnesia-linux-amd64.tar.gz\n%s  amnesia-windows-amd64.exe\n", suma(archivo), suma(exe))),
	}}
}

func soloUnix(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("el binario de prueba es un guion de shell")
	}
}

func TestActualizarDeVerdad(t *testing.T) {
	soloUnix(t)
	srv := nuevaRelease(t, "v0.2.0", guion("v0.2.0")).servir(t)
	d := &Descargador{API: srv.URL + "/releases", Agente: "amnesia/test"}
	ctx := context.Background()
	rel, err := d.Buscar(ctx, "")
	if err != nil || rel.Tag != "v0.2.0" {
		t.Fatalf("buscar: %+v %v", rel, err)
	}
	datos, err := d.bajarPara(ctx, rel, "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	ruta := filepath.Join(t.TempDir(), "amnesia")
	if err := os.WriteFile(ruta, guion("v0.1.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Instalar(ctx, ruta, datos, "v0.2.0"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ruta, "version").Output()
	if err != nil || strings.TrimSpace(string(out)) != "v0.2.0" {
		t.Fatalf("instalado: %q %v", out, err)
	}
	if fi, _ := os.Stat(ruta); fi.Mode().Perm() != 0o755 {
		t.Fatalf("permisos: %v", fi.Mode())
	}
	restos, _ := filepath.Glob(filepath.Join(filepath.Dir(ruta), ".amnesia-nuevo-*"))
	if len(restos) != 0 {
		t.Fatalf("temporales sin borrar: %v", restos)
	}
}

func TestBuscarPorVersion(t *testing.T) {
	srv := nuevaRelease(t, "v0.1.1", guion("v0.1.1")).servir(t)
	d := &Descargador{API: srv.URL + "/releases"}
	for _, tag := range []string{"v0.1.1", "0.1.1"} {
		if rel, err := d.Buscar(context.Background(), tag); err != nil || rel.Tag != "v0.1.1" {
			t.Fatalf("%s: %+v %v", tag, rel, err)
		}
	}
	if _, err := d.Buscar(context.Background(), "v9.9.9"); err == nil || !strings.Contains(err.Error(), "no hay una release v9.9.9") {
		t.Fatalf("inexistente: %v", err)
	}
	if _, err := d.Buscar(context.Background(), "latest; rm"); err == nil {
		t.Fatal("una versión que no es versión no llega a la URL")
	}
}

func TestSumaQueNoCoincideNoInstalaNada(t *testing.T) {
	soloUnix(t)
	f := nuevaRelease(t, "v0.2.0", guion("v0.2.0"))
	f.archivos["amnesia-linux-amd64.tar.gz"] = tgz(t, "amnesia-linux-amd64/amnesia", guion("v6.6.6")) // cambiado tras firmar
	srv := f.servir(t)
	d := &Descargador{API: srv.URL + "/releases"}
	rel, _ := d.Buscar(context.Background(), "")
	if _, err := d.bajarPara(context.Background(), rel, "linux", "amd64"); !errors.Is(err, ErrSumaNoCoincide) {
		t.Fatalf("quiero ErrSumaNoCoincide: %v", err)
	}
}

func TestSinSumasOSinArchivo(t *testing.T) {
	f := nuevaRelease(t, "v0.2.0", guion("v0.2.0"))
	delete(f.archivos, "SHA256SUMS")
	d := &Descargador{API: f.servir(t).URL + "/releases"}
	rel, _ := d.Buscar(context.Background(), "")
	if _, err := d.bajarPara(context.Background(), rel, "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "SHA256SUMS") {
		t.Fatalf("sin SHA256SUMS no se instala: %v", err)
	}
	g := nuevaRelease(t, "v0.2.0", guion("v0.2.0"))
	d = &Descargador{API: g.servir(t).URL + "/releases"}
	rel, _ = d.Buscar(context.Background(), "")
	if _, err := d.bajarPara(context.Background(), rel, "linux", "arm64"); !errors.Is(err, ErrSinArchivo) {
		t.Fatalf("arm64 no está en esta release: %v", err)
	}
	if _, err := d.bajarPara(context.Background(), rel, "darwin", "arm64"); !errors.Is(err, ErrSinArchivo) {
		t.Fatalf("macOS no tiene binario: %v", err)
	}
}

func TestBinarioQueNoDiceSuVersionNoSeInstala(t *testing.T) {
	soloUnix(t)
	ruta := filepath.Join(t.TempDir(), "amnesia")
	if err := os.WriteFile(ruta, guion("v0.1.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, malo := range [][]byte{guion("v0.1.9"), []byte("#!/bin/sh\nexit 3\n"), []byte("basura")} {
		if err := Instalar(context.Background(), ruta, malo, "v0.2.0"); err == nil {
			t.Fatalf("%q se instaló", malo)
		}
		out, _ := exec.Command(ruta, "version").Output()
		if strings.TrimSpace(string(out)) != "v0.1.1" {
			t.Fatalf("el instalado cambió: %q", out)
		}
	}
	restos, _ := filepath.Glob(filepath.Join(filepath.Dir(ruta), ".amnesia-nuevo-*"))
	if len(restos) != 0 {
		t.Fatalf("temporales sin borrar: %v", restos)
	}
}

func TestSumaDe(t *testing.T) {
	sumas := []byte(strings.Repeat("a", 64) + "  amnesia-linux-amd64.tar.gz\n" + strings.Repeat("B", 64) + " *amnesia-windows-amd64.exe\ncorta  SHA256SUMS\n")
	if s, err := sumaDe(sumas, "amnesia-windows-amd64.exe"); err != nil || s != strings.Repeat("b", 64) {
		t.Fatalf("%q %v", s, err)
	}
	if _, err := sumaDe(sumas, "amnesia-linux-arm64.tar.gz"); err == nil {
		t.Fatal("falta")
	}
	if _, err := sumaDe(sumas, "SHA256SUMS"); err == nil {
		t.Fatal("una suma que no es SHA-256 no vale")
	}
}

func TestNombreArchivo(t *testing.T) {
	casos := map[[2]string]string{
		{"linux", "amd64"}: "amnesia-linux-amd64.tar.gz", {"linux", "arm64"}: "amnesia-linux-arm64.tar.gz",
		{"windows", "amd64"}: "amnesia-windows-amd64.exe", {"darwin", "arm64"}: "", {"linux", "386"}: "",
	}
	for k, quiero := range casos {
		if got, _ := NombreArchivo(k[0], k[1]); got != quiero {
			t.Errorf("%v: %q, quiero %q", k, got, quiero)
		}
	}
}
