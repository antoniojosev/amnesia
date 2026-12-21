package gh

import (
	"context"
	"strings"
	"testing"
)

func TestParsearVersion(t *testing.T) {
	for in, want := range map[string]string{
		"gh version 2.108.0 (2026-12-16)\nhttps://github.com/cli/cli/releases/tag/v2.108.0\n": "2.108.0",
		"gh version 2.4.0+dfsg1 (2022-03-23 Debian 2.4.0+dfsg1-2)":                            "2.4.0+dfsg1",
		"":        "",
		"basura":  "",
		"version": "",
	} {
		if got := ParsearVersion([]byte(in)); got != want {
			t.Errorf("ParsearVersion(%q) = %q, se esperaba %q", in, got, want)
		}
	}
}

func TestParsearCuentas(t *testing.T) {
	out := `{"hosts":{"github.com":[
	  {"state":"success","active":false,"host":"github.com","login":"olgar-trabajo","scopes":"repo","gitProtocol":"https"},
	  {"state":"success","active":true,"host":"github.com","login":"olgar","tokenSource":"/home/ana/.config/gh/hosts.yml","scopes":"gist, read:org, repo","gitProtocol":"ssh"}],
	  "ghe.nimbo.dev":[{"state":"error","error":"HTTP 401: Bad credentials","active":true,"host":"ghe.nimbo.dev","login":"olga"}]}}`
	cs, err := ParsearCuentas([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 {
		t.Fatalf("cuentas = %d, se esperaban 3", len(cs))
	}
	if cs[0].Login != "olgar" || !cs[0].Activa || !cs[0].Valida || cs[0].Protocolo != "ssh" || strings.Join(cs[0].Scopes, ",") != "gist,read:org,repo" {
		t.Errorf("primera cuenta (la activa de github.com) = %+v", cs[0])
	}
	if cs[1].Login != "olgar-trabajo" || cs[1].Activa {
		t.Errorf("segunda cuenta = %+v", cs[1])
	}
	if cs[2].Host != "ghe.nimbo.dev" || cs[2].Valida || cs[2].Error != "HTTP 401: Bad credentials" {
		t.Errorf("tercera cuenta = %+v", cs[2])
	}
	if vacias, err := ParsearCuentas([]byte(`{"hosts":{}}`)); err != nil || len(vacias) != 0 || vacias == nil {
		t.Errorf("sin sesión: %v %v", vacias, err)
	}
	if _, err := ParsearCuentas([]byte("no es json")); err == nil {
		t.Error("una salida que no es JSON debe fallar")
	}
}

func TestSesion(t *testing.T) {
	var envs [][]string
	c := Cliente{Ejecutar: func(_ context.Context, _ string, env []string, args ...string) ([]byte, error) {
		envs = append(envs, env)
		switch strings.Join(args, " ") {
		case "--version":
			return []byte("gh version 2.108.0 (2026-12-16)\n"), nil
		case "auth status --json hosts":
			return []byte(`{"hosts":{"github.com":[{"state":"success","active":true,"host":"github.com","login":"olgar"}]}}`), nil
		}
		t.Fatalf("argumentos inesperados: %v", args)
		return nil, nil
	}}
	s, err := c.Sesion(context.Background(), "/home/ana/.config/gh-trabajo")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Instalado || s.Version != "2.108.0" || !s.ConSesion() || s.Cuentas[0].Login != "olgar" || s.SinDetalle {
		t.Errorf("sesión = %+v", s)
	}
	for _, env := range envs {
		if !contiene(env, "GH_CONFIG_DIR=/home/ana/.config/gh-trabajo") || !contiene(env, "GH_PROMPT_DISABLED=1") {
			t.Errorf("gh debe correr con el GH_CONFIG_DIR del workspace y sin preguntar: %v", env)
		}
	}
}

func TestSesionGHAntiguo(t *testing.T) {
	conSesion := true
	c := Cliente{Ejecutar: func(_ context.Context, _ string, _ []string, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "--version":
			return []byte("gh version 2.4.0\n"), nil
		case "auth status --json hosts":
			return nil, &ErrSalida{Codigo: 1, Stderr: "unknown flag: --json"}
		case "auth status":
			if conSesion {
				return nil, nil
			}
			return nil, &ErrSalida{Codigo: 1, Stderr: "You are not logged into any GitHub hosts. Run gh auth login to authenticate."}
		}
		return nil, nil
	}}
	s, err := c.Sesion(context.Background(), "")
	if err != nil || !s.SinDetalle || !s.ConSesion() {
		t.Errorf("gh antiguo con sesión: %+v %v", s, err)
	}
	conSesion = false
	s, err = c.Sesion(context.Background(), "")
	if err != nil || !s.SinDetalle || s.ConSesion() {
		t.Errorf("gh antiguo sin sesión: %+v %v", s, err)
	}
}

func contiene(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
