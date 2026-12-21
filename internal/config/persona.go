package config

import (
	"os/user"
	"regexp"
	"strings"
)

var noPersona = regexp.MustCompile(`[^a-z0-9._-]+`)

// PersonaDelSistema es la persona por defecto cuando ni la config (person) ni
// AMNESIA_PERSON dicen otra: el usuario del sistema operativo, en minúsculas y
// sin dominio (en Windows «EQUIPO\ana» da «ana»). Sin ella un daemon recién
// instalado no puede atribuir nada a nadie y rechaza crear tarjetas. "" si el
// sistema no da un nombre usable.
func PersonaDelSistema() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return LimpiarPersona(u.Username)
}

// LimpiarPersona deja un nombre de usuario como id de persona: sin dominio, en
// minúsculas y solo con [a-z0-9._-] (los dos puntos separan partes del autor).
func LimpiarPersona(nombre string) string {
	if i := strings.LastIndexAny(nombre, `\/`); i >= 0 {
		nombre = nombre[i+1:]
	}
	if i := strings.Index(nombre, "@"); i >= 0 {
		nombre = nombre[:i]
	}
	p := strings.Trim(noPersona.ReplaceAllString(strings.ToLower(strings.TrimSpace(nombre)), "-"), "-.")
	if len(p) > 32 {
		p = p[:32]
	}
	return p
}
