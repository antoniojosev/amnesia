package domain

import (
	"strings"
	"testing"
)

func TestImagenValida(t *testing.T) {
	for _, ok := range []string{
		"axllent/mailpit:v1.31", "axllent/mailpit", "mailpit", "mailpit:latest",
		"registro.local:5000/equipo/mailpit:v1", "ghcr.io/axllent/mailpit:v1.31.5",
		"axllent/mailpit@sha256:" + strings.Repeat("a", 64),
	} {
		if !ImagenValida(ok) {
			t.Errorf("%q debía valer", ok)
		}
	}
	for _, mal := range []string{
		"", "-x", "--privileged", "a b", "a;b", "$(x)", "axllent/MAILPIT", "axllent/mailpit:", "axllent//mailpit",
		"axllent/mailpit\n", strings.Repeat("a", 300),
	} {
		if ImagenValida(mal) {
			t.Errorf("%q no debía valer", mal)
		}
	}
}
