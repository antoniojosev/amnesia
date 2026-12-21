package workspace

import (
	"errors"
	"strings"
	"testing"
)

type shellFalsa struct {
	env map[string]string
	err error
}

func (s shellFalsa) Entorno() (map[string]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := map[string]string{}
	for k, v := range s.env {
		out[k] = v
	}
	return out, nil
}

func (s shellFalsa) Problema() string {
	if s.err != nil {
		return s.err.Error()
	}
	return ""
}

func conShell(t *testing.T, r ResolutorShell) {
	t.Helper()
	UsarShell(r)
	t.Cleanup(func() { UsarShell(nil) })
}

func mapa(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

var shellDePrueba = map[string]string{
	"PATH": "/home/ana/.fnm/bin:/usr/bin", "LANG": "es_VE.UTF-8", "GRAFANA_URL": "https://g",
	"AWS_PROFILE": "qa", "GH_TOKEN": "ghp_personal", "ANTHROPIC_API_KEY": "sk-personal",
	"CLAUDE_CONFIG_DIR": "/home/ana/.claude-personal",
}

func TestHeredarPasaTodoLoDeLaShell(t *testing.T) {
	conShell(t, shellFalsa{env: shellDePrueba})
	m := mapa(EntornoProceso(Workspace{Nombre: "w"}, nil))
	for _, k := range []string{"GRAFANA_URL", "AWS_PROFILE", "GH_TOKEN"} {
		if m[k] != shellDePrueba[k] {
			t.Errorf("%s = %q", k, m[k])
		}
	}
	if m["PATH"] != shellDePrueba["PATH"] {
		t.Errorf("el PATH de la shell manda sobre el del daemon: %q", m["PATH"])
	}
	if m["AMNESIA_WORKSPACE"] != "w" {
		t.Error("amnesia sigue fijando lo suyo")
	}
}

func TestLaIdentidadDelWorkspaceTapaLaDeLaShell(t *testing.T) {
	conShell(t, shellFalsa{env: shellDePrueba})
	ws := Workspace{Nombre: "cliente", Identidad: Identidad{GhConfigDir: "/home/ana/.gh-cliente", ClaudeConfigDir: "/home/ana/.claude-cliente"}}
	m := mapa(EntornoProceso(ws, nil))
	for _, k := range []string{"GH_TOKEN", "ANTHROPIC_API_KEY"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s de la shell no debe llegar a un workspace con identidad propia", k)
		}
	}
	if m["CLAUDE_CONFIG_DIR"] != "/home/ana/.claude-cliente" || m["GH_CONFIG_DIR"] != "/home/ana/.gh-cliente" {
		t.Errorf("identidad: %v", m)
	}
	if m["GRAFANA_URL"] != "https://g" {
		t.Error("lo que no es identidad sí se hereda")
	}
}

func TestListaSoloPasaLoNombradoYLasBasicas(t *testing.T) {
	conShell(t, shellFalsa{env: shellDePrueba})
	ws := Workspace{Nombre: "w", Entorno: Entorno{Shell: ShellLista, Variables: []string{"AWS_PROFILE"}}}
	m := mapa(EntornoProceso(ws, nil))
	if m["AWS_PROFILE"] != "qa" || m["PATH"] != shellDePrueba["PATH"] || m["LANG"] != "es_VE.UTF-8" {
		t.Errorf("faltan las nombradas o las básicas: %v", m)
	}
	for _, k := range []string{"GRAFANA_URL", "GH_TOKEN"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s no está en la lista", k)
		}
	}
}

func TestNadaYExcluir(t *testing.T) {
	conShell(t, shellFalsa{env: shellDePrueba})
	if _, ok := mapa(EntornoProceso(Workspace{Entorno: Entorno{Shell: ShellNada}}, nil))["GRAFANA_URL"]; ok {
		t.Error("modo nada no hereda")
	}
	m := mapa(EntornoProceso(Workspace{Entorno: Entorno{Excluir: []string{"GH_TOKEN"}}}, nil))
	if _, ok := m["GH_TOKEN"]; ok || m["GRAFANA_URL"] == "" {
		t.Errorf("excluir: %v", m)
	}
}

func TestExtraYAmnesiaMandanSobreLaShell(t *testing.T) {
	conShell(t, shellFalsa{env: map[string]string{"PATH": "/usr/bin", "AMNESIA_WORKTREE": "/falso", "MI": "shell"}})
	m := mapa(EntornoProceso(Workspace{Nombre: "w"}, map[string]string{"AMNESIA_WORKTREE": "/real", "MI": "extra"}))
	if m["AMNESIA_WORKTREE"] != "/real" || m["MI"] != "extra" {
		t.Errorf("%v", m)
	}
}

func TestSiLaShellFallaQuedaElMinimoYSeVeElProblema(t *testing.T) {
	conShell(t, shellFalsa{err: errors.New("la shell zsh tardó más de 10s")})
	m := mapa(EntornoProceso(Workspace{Nombre: "w"}, nil))
	if _, ok := m["GRAFANA_URL"]; ok {
		t.Error("sin shell no hay nada que heredar")
	}
	if ProblemaShell(Workspace{}) == "" {
		t.Error("el problema debe verse")
	}
	if ProblemaShell(Workspace{Entorno: Entorno{Shell: ShellNada}}) != "" {
		t.Error("en modo nada no hay problema que mostrar")
	}
}

func TestValidarEntorno(t *testing.T) {
	for _, e := range []Entorno{{Shell: "todo"}, {Variables: []string{"MAL-NOMBRE"}}, {Excluir: []string{"A=B"}}} {
		if e.validar() == nil {
			t.Errorf("%+v debía ser inválido", e)
		}
	}
	for _, e := range []Entorno{{}, {Shell: ShellLista, Variables: []string{"AWS_PROFILE"}}, {Shell: ShellNada}} {
		if err := e.validar(); err != nil {
			t.Errorf("%+v: %v", e, err)
		}
	}
}
