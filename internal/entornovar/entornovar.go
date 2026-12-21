// Package entornovar lee variables de entorno AMNESIA_* aceptando, una versión
// más, el nombre antiguo en español como respaldo. Solo se usa donde amnesia LEE
// una variable (hooks, CLI, sensor, puente…); donde la EXPORTA a procesos hijos
// se pone únicamente el nombre nuevo.
package entornovar

import "os"

// Leer devuelve el valor de nuevo y, si está vacío, el de antiguo.
func Leer(nuevo, antiguo string) string {
	return LeerCon(os.Getenv, nuevo, antiguo)
}

// LeerCon es Leer con una fuente de entorno inyectable (para hooks y tests).
func LeerCon(env func(string) string, nuevo, antiguo string) string {
	if v := env(nuevo); v != "" {
		return v
	}
	return env(antiguo)
}
