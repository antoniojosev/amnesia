package actualizacion

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Release es una release publicada con sus archivos.
type Release struct {
	Tag      string
	URL      string
	Archivos map[string]string // nombre → URL de descarga
}

// MaxDescarga acota lo que se baja de cada archivo (el .exe de Windows lleva
// dentro el binario de Linux: unos 60 MB).
const MaxDescarga = 256 << 20

// ErrSinArchivo: la release no trae el archivo de este sistema o arquitectura.
var ErrSinArchivo = errors.New("la release no trae un binario para este sistema")

// ErrSumaNoCoincide: lo descargado no es lo que dice SHA256SUMS.
var ErrSumaNoCoincide = errors.New("la suma SHA-256 de la descarga no coincide con SHA256SUMS")

// Descargador baja releases de GitHub.
type Descargador struct {
	API     string // base de la API de releases; por defecto la del repo
	Cliente *http.Client
	Agente  string // User-Agent
}

func (d *Descargador) cliente() *http.Client {
	if d.Cliente != nil {
		return d.Cliente
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

func (d *Descargador) base() string {
	if d.API != "" {
		return strings.TrimSuffix(d.API, "/")
	}
	return strings.TrimSuffix(APIPorDefecto, "/latest")
}

// Buscar devuelve la release de tag («v0.2.0») o, vacío, la última publicada.
func (d *Descargador) Buscar(ctx context.Context, tag string) (Release, error) {
	url := d.base() + "/latest"
	if tag != "" {
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		if _, ok := parsear(tag); !ok {
			return Release{}, fmt.Errorf("versión no válida: %q", tag)
		}
		url = d.base() + "/tags/" + tag
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", d.Agente)
	resp, err := d.cliente().Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		if tag != "" {
			return Release{}, fmt.Errorf("no hay una release %s publicada", tag)
		}
		return Release{}, errors.New("aún no hay ninguna release publicada")
	}
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("GitHub respondió %s", resp.Status)
	}
	var r struct {
		Tag    string `json:"tag_name"`
		URL    string `json:"html_url"`
		Assets []struct {
			Nombre string `json:"name"`
			URL    string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&r); err != nil {
		return Release{}, fmt.Errorf("leyendo la release: %w", err)
	}
	if _, ok := parsear(r.Tag); !ok {
		return Release{}, fmt.Errorf("la release no tiene una versión válida: %q", r.Tag)
	}
	rel := Release{Tag: r.Tag, URL: r.URL, Archivos: map[string]string{}}
	for _, a := range r.Assets {
		rel.Archivos[a.Nombre] = a.URL
	}
	return rel, nil
}

// NombreArchivo es el archivo de la release para goos/goarch.
func NombreArchivo(goos, goarch string) (string, bool) {
	switch {
	case goos == "linux" && (goarch == "amd64" || goarch == "arm64"):
		return "amnesia-linux-" + goarch + ".tar.gz", true
	case goos == "windows" && goarch == "amd64":
		return "amnesia-windows-amd64.exe", true
	}
	return "", false
}

// Bajar descarga el binario de rel para este sistema, lo verifica contra
// SHA256SUMS y devuelve el ejecutable (sacado del .tar.gz en Linux).
func (d *Descargador) Bajar(ctx context.Context, rel Release) ([]byte, error) {
	return d.bajarPara(ctx, rel, runtime.GOOS, runtime.GOARCH)
}

func (d *Descargador) bajarPara(ctx context.Context, rel Release, goos, goarch string) ([]byte, error) {
	nombre, ok := NombreArchivo(goos, goarch)
	if !ok {
		return nil, fmt.Errorf("%w (%s/%s)", ErrSinArchivo, goos, goarch)
	}
	url, ok := rel.Archivos[nombre]
	if !ok {
		return nil, fmt.Errorf("%w: falta %s en %s", ErrSinArchivo, nombre, rel.Tag)
	}
	urlSumas, ok := rel.Archivos["SHA256SUMS"]
	if !ok {
		return nil, fmt.Errorf("la release %s no trae SHA256SUMS: no se puede verificar", rel.Tag)
	}
	sumas, err := d.bajar(ctx, urlSumas, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("bajando SHA256SUMS: %w", err)
	}
	esperada, err := sumaDe(sumas, nombre)
	if err != nil {
		return nil, err
	}
	datos, err := d.bajar(ctx, url, MaxDescarga)
	if err != nil {
		return nil, fmt.Errorf("bajando %s: %w", nombre, err)
	}
	if h := sha256.Sum256(datos); hex.EncodeToString(h[:]) != esperada {
		return nil, fmt.Errorf("%w (%s)", ErrSumaNoCoincide, nombre)
	}
	if !strings.HasSuffix(nombre, ".tar.gz") {
		return datos, nil
	}
	return sacarDelTar(datos, strings.TrimSuffix(nombre, ".tar.gz")+"/amnesia")
}

func (d *Descargador) bajar(ctx context.Context, url string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", d.Agente)
	req.Header.Set("Accept", "application/octet-stream")
	resp, err := d.cliente().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("respondió %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("pasa de %d MB", max>>20)
	}
	return b, nil
}

// sumaDe busca nombre en un SHA256SUMS («<hex>  <nombre>» por línea).
func sumaDe(sumas []byte, nombre string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sumas))
	for sc.Scan() {
		campos := strings.Fields(sc.Text())
		if len(campos) == 2 && strings.TrimPrefix(campos[1], "*") == nombre {
			if len(campos[0]) != 64 {
				break
			}
			return strings.ToLower(campos[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS no trae la suma de %s", nombre)
}

func sacarDelTar(tgz []byte, ruta string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, fmt.Errorf("abriendo el .tar.gz: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("el .tar.gz no trae %s", ruta)
		}
		if err != nil {
			return nil, fmt.Errorf("leyendo el .tar.gz: %w", err)
		}
		if h.Typeflag == tar.TypeReg && filepath.ToSlash(filepath.Clean(h.Name)) == ruta {
			return io.ReadAll(io.LimitReader(tr, MaxDescarga))
		}
	}
}

// Instalar reemplaza el ejecutable de ruta por datos sin dejarlo nunca a medias:
// escribe un temporal en la misma carpeta, lo ejecuta con «version» (debe
// arrancar y decir tag) y solo entonces lo renombra encima. En Windows un .exe en
// uso no se puede pisar, pero sí renombrar: el anterior queda como <ruta>.old y
// se borra en la siguiente actualización.
func Instalar(ctx context.Context, ruta string, datos []byte, tag string) error {
	dir := filepath.Dir(ruta)
	tmp, err := os.CreateTemp(dir, ".amnesia-nuevo-*")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("sin permiso para escribir en %s: si lo instalaste con un gestor de paquetes, actualiza con él", dir)
		}
		return err
	}
	limpiar := func() { tmp.Close(); os.Remove(tmp.Name()) }
	if _, err := tmp.Write(datos); err != nil {
		limpiar()
		return err
	}
	if err := tmp.Sync(); err != nil {
		limpiar()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := probar(ctx, tmp.Name(), tag); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if runtime.GOOS == "windows" {
		viejo := ruta + ".old"
		_ = os.Remove(viejo)
		if err := os.Rename(ruta, viejo); err != nil && !errors.Is(err, os.ErrNotExist) {
			os.Remove(tmp.Name())
			return err
		}
	}
	if err := os.Rename(tmp.Name(), ruta); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// probar ejecuta «<ruta> version» y comprueba que dice tag.
func probar(ctx context.Context, ruta, tag string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, ruta, "version").Output()
	if err != nil {
		return fmt.Errorf("el binario descargado no arranca: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != tag {
		return fmt.Errorf("el binario descargado dice ser %q, no %s", got, tag)
	}
	return nil
}
