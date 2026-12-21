//go:build !linux && !darwin

package sensor

import "os"

// ponerRaw no se sabe hacer en este sistema: la pregunta a la terminal no se hace
// (falla en silencio y el agente arranca sin ese contexto).
func ponerRaw(*os.File) (func(), bool) { return nil, false }
