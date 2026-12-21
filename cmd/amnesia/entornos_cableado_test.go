package main

import (
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

// El ejecutor propio recibe un constructor de entorno (Config.Entorno): sin el
// workspace del dueño cargado cae al entorno mínimo más lo que pide el Spec, y
// nunca hereda el entorno del daemon.
func TestEntornoDeSpecNoHeredaElEntornoDelDaemon(t *testing.T) {
	t.Setenv("SECRETO_DEL_DAEMON", "no-debe-heredarse")
	f := entornoDeSpec(&app.Trabajo{})
	if f == nil {
		t.Fatal("montarEntornos pasa entornoDeSpec al ejecutor: no puede ser nil")
	}
	env := f(contratos.Spec{Dueño: "amnesia/no-existe/T-1", Env: map[string]string{"AMNESIA_ENV": "t-1"}})
	todo := strings.Join(env, "\n")
	if !strings.Contains(todo, "AMNESIA_ENV=t-1") {
		t.Errorf("falta lo que pide el Spec:\n%s", todo)
	}
	if strings.Contains(todo, "SECRETO_DEL_DAEMON") {
		t.Errorf("heredó el entorno del daemon:\n%s", todo)
	}
}
