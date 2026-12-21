// Package acceso autentica a quien habla con el daemon.
//
// El daemon escucha en loopback, pero en un equipo con varios usuarios (o con
// distros WSL, contenedores…) loopback no significa «la misma persona»: cualquier
// proceso de cualquier usuario llega a 127.0.0.1. Por eso toda la API exige una
// credencial:
//
//   - El token del daemon (Authorization: Bearer …). Vive en <home>/run/token con
//     permisos 0600: solo el usuario que corre el daemon lo lee. Lo usan la CLI,
//     los hooks y los agentes que el daemon lanza (variable AMNESIA_TOKEN).
//   - Una cookie de sesión del navegador, que se obtiene canjeando un código de
//     un solo uso (`amnesia open`). Es una firma HMAC con el token y una fecha de
//     caducidad: sobrevive a los reinicios del daemon y deja de valer si el token
//     cambia.
//   - El token de un vínculo (ver vinculos.go): otro daemon (el orquestador) al
//     que este le dio acceso con un alcance.
//
// Quedan sin credencial solo lo que no expone nada: /healthz, el canje del
// código y los archivos de la interfaz (que sin cookie no pueden pedir datos).
package acceso

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// EnvToken es la variable con el token del daemon en las terminales y agentes
	// que el daemon lanza.
	EnvToken = "AMNESIA_TOKEN"
	// NombreCookie es la cookie de sesión del navegador.
	NombreCookie = "amnesia_sesion"
	// DuracionCookie es cuánto vale una cookie; se renueva sola cuando queda menos
	// de la mitad.
	DuracionCookie = 30 * 24 * time.Hour
	// ArchivoToken es el nombre del archivo del token dentro de <home>/run.
	ArchivoToken = "token"
)

// Modos de config.yaml (clave auth).
const (
	// ModoExigir rechaza con 401 toda petición sin credencial. Es el defecto.
	ModoExigir = "enforce"
	// ModoPermisivo deja pasar lo que no trae credencial y lo anota en el log:
	// sirve para detectar clientes que falten al actualizar. No es para quedarse.
	ModoPermisivo = "permissive"
)

// ValidarModo comprueba el valor de auth ("" = el defecto).
func ValidarModo(m string) error {
	switch m {
	case "", ModoExigir, ModoPermisivo:
		return nil
	}
	return fmt.Errorf("auth: %q no es válido (enforce | permissive)", m)
}

// RutaToken es dónde vive el token del daemon de home.
func RutaToken(home string) string { return filepath.Join(home, "run", ArchivoToken) }

// longitud del token en bytes aleatorios (se guarda en hex).
const bytesToken = 32

// CargarOCrear lee el token de ruta o, si no existe, lo crea con permisos 0600.
// Si el archivo existe con permisos para el grupo u otros, los corrige: un token
// legible por otros no protege nada.
func CargarOCrear(ruta string) (string, error) {
	if t, err := Leer(ruta); err == nil {
		return t, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(ruta), 0o700); err != nil {
		return "", fmt.Errorf("creando %s: %w", filepath.Dir(ruta), err)
	}
	b := make([]byte, bytesToken)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	t := hex.EncodeToString(b)
	f, err := os.OpenFile(ruta, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return Leer(ruta) // otro proceso lo creó a la vez
	}
	if err != nil {
		return "", fmt.Errorf("creando el token: %w", err)
	}
	if _, err := f.WriteString(t + "\n"); err != nil {
		f.Close()
		return "", fmt.Errorf("escribiendo el token: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return t, nil
}

// Leer lee un token de ruta y corrige sus permisos si son demasiado abiertos.
func Leer(ruta string) (string, error) {
	st, err := os.Stat(ruta)
	if err != nil {
		return "", err
	}
	if st.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(ruta, 0o600)
	}
	b, err := os.ReadFile(ruta)
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(b))
	if len(t) < 32 {
		return "", fmt.Errorf("el token de %s está vacío o es demasiado corto", ruta)
	}
	return t, nil
}

// Iguales compara dos secretos en tiempo constante.
func Iguales(a, b string) bool {
	return a != "" && b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Bearer extrae el token de una cabecera Authorization ("" si no es Bearer).
func Bearer(cabecera string) string {
	esquema, valor, ok := strings.Cut(strings.TrimSpace(cabecera), " ")
	if !ok || !strings.EqualFold(esquema, "Bearer") {
		return ""
	}
	return strings.TrimSpace(valor)
}

// Cookie firma una cookie de sesión que caduca en caduca.
func Cookie(token string, caduca time.Time) string {
	exp := strconv.FormatInt(caduca.Unix(), 10)
	return exp + "." + firmar(token, "sesion:"+exp)
}

// CookieValida dice si v es una cookie firmada con token y aún vigente, y cuándo caduca.
func CookieValida(token, v string, ahora time.Time) (time.Time, bool) {
	exp, firma, ok := strings.Cut(v, ".")
	if !ok || exp == "" || firma == "" {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(exp, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	caduca := time.Unix(n, 0)
	if !ahora.Before(caduca) || caduca.Sub(ahora) > DuracionCookie+time.Hour {
		return time.Time{}, false
	}
	if !hmac.Equal([]byte(firma), []byte(firmar(token, "sesion:"+exp))) {
		return time.Time{}, false
	}
	return caduca, true
}

func firmar(token, mensaje string) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte(mensaje))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Huella es el hash con el que se guarda un token ajeno (de un vínculo): quien lea
// el archivo de vínculos no obtiene tokens usables.
func Huella(token string) string {
	s := sha256.Sum256([]byte(token))
	return hex.EncodeToString(s[:])
}

// Aleatorio devuelve n bytes aleatorios en base64 URL sin relleno.
func Aleatorio(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CabeceraBearerEnv es el valor de Authorization en las configuraciones de Claude
// Code (hooks http y servidores MCP): el token sale de la variable de entorno de
// la sesión, nunca va escrito en el archivo.
const CabeceraBearerEnv = "Bearer ${" + EnvToken + "}"

// CabeceraBearerOpenCode es lo mismo con la sintaxis de OpenCode.
const CabeceraBearerOpenCode = "Bearer {env:" + EnvToken + "}"

// ConAutorizacion devuelve una copia de cabeceras con Authorization para una
// configuración de Claude Code.
func ConAutorizacion(cabeceras map[string]string) map[string]string {
	out := make(map[string]string, len(cabeceras)+1)
	for k, v := range cabeceras {
		out[k] = v
	}
	out["Authorization"] = CabeceraBearerEnv
	return out
}
