package trapline

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Archivos de la carpeta de trapline (<home>/trapline).
const (
	// ArchivoAcceso guarda las credenciales: administrador, bootstrap_token y el
	// token con que amnesia opera. Va con permisos 0600 y jamás se loguea ni se
	// devuelve por la API.
	ArchivoAcceso = "acceso.json"
	// archivoEstado guarda lo que no es secreto: el puerto y la unidad del ejecutor.
	archivoEstado = "estado.json"
	// ArchivoBase es la base SQLite de trapline.
	ArchivoBase = "trapline.db"
	// ArchivoLog es el log del servidor.
	ArchivoLog = "trapline.log"
)

// acceso son las credenciales de la instancia de trapline de amnesia.
//
// trapline devuelve el bootstrap_token una sola vez y el setup se cierra tras
// su primer uso: perder este archivo deja la base sin forma de operarla desde
// amnesia (hay que empezar con otra base). Por eso se guarda el bootstrap_token
// y no solo el token operativo: si el operativo se revoca, con él se acuña otro.
//
// Excepción explícita a «los secretos nunca se guardan» (CLAUDE.md): también se
// guarda la clave del administrador, que amnesia genera al azar para esta
// instancia y que es la única forma de entrar al panel. Va en un archivo 0600
// dentro de una carpeta 0700 y nunca se loguea ni se devuelve por la API.
type acceso struct {
	Usuario   string `json:"usuario"`
	Clave     string `json:"clave"`
	Bootstrap string `json:"bootstrap_token,omitempty"`
	Token     string `json:"token,omitempty"`
}

// estado es lo que amnesia recuerda del proceso de trapline entre reinicios.
type estado struct {
	Puerto int    `json:"puerto,omitempty"`
	Unidad string `json:"unidad,omitempty"`
}

// ErrSinCredenciales: la base de trapline ya tiene administrador pero amnesia no
// guarda sus credenciales (se perdió el archivo de acceso).
var ErrSinCredenciales = errors.New("la base de trapline ya tiene administrador pero amnesia no guarda sus credenciales")

func (a *Adaptador) ruta(nombre string) string { return filepath.Join(a.cfg.Dir, nombre) }

// leerJSON lee un archivo JSON de la carpeta; no existir no es un error.
func (a *Adaptador) leerJSON(nombre string, destino any) (bool, error) {
	b, err := os.ReadFile(a.ruta(nombre))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("leer %s: %w", nombre, err)
	}
	if err := json.Unmarshal(b, destino); err != nil {
		return false, fmt.Errorf("%s está dañado: bórralo para que amnesia lo rehaga", nombre)
	}
	return true, nil
}

// escribirJSON escribe el archivo de forma atómica, con permisos de solo el
// dueño, en una carpeta 0700.
func (a *Adaptador) escribirJSON(nombre string, v any) error {
	if err := os.MkdirAll(a.cfg.Dir, 0o700); err != nil {
		return fmt.Errorf("carpeta de trapline: %w", err)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(a.cfg.Dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("escribir %s: %w", nombre, err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("escribir %s: %w", nombre, err)
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("escribir %s: %w", nombre, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("escribir %s: %w", nombre, err)
	}
	if err := os.Rename(tmp.Name(), a.ruta(nombre)); err != nil {
		return fmt.Errorf("escribir %s: %w", nombre, err)
	}
	return nil
}

func (a *Adaptador) leerAcceso() (acceso, bool, error) {
	var ac acceso
	ok, err := a.leerJSON(ArchivoAcceso, &ac)
	return ac, ok && ac.Usuario != "", err
}

func (a *Adaptador) guardarAcceso(ac acceso) error { return a.escribirJSON(ArchivoAcceso, ac) }

func (a *Adaptador) leerEstado() estado {
	var e estado
	if _, err := a.leerJSON(archivoEstado, &e); err != nil {
		return estado{} // un estado dañado se rehace: solo es una pista
	}
	return e
}

func (a *Adaptador) guardarEstado(e estado) error { return a.escribirJSON(archivoEstado, e) }

// claveAleatoria devuelve n bytes aleatorios en base64 sin relleno.
func claveAleatoria(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
