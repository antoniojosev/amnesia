package manifiesto

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPuertosConRangoSeMarcan(t *testing.T) {
	for _, c := range []struct {
		entrada any
		want    Puerto
	}{
		{"9100-9102:9100-9102", Puerto{Publicado: 9100, Interno: 9100, Rango: true}},
		{"127.0.0.1:9100-9102:9100-9102/udp", Puerto{Publicado: 9100, Interno: 9100, Protocolo: "udp", Rango: true}},
		{"3000-3005", Puerto{Interno: 3000, Rango: true}},
		{"8080:80", Puerto{Publicado: 8080, Interno: 80}},
		{map[string]any{"target": 80, "published": "8000-8010"}, Puerto{Publicado: 8000, Interno: 80, Rango: true}},
		{map[string]any{"target": 80, "published": 8000}, Puerto{Publicado: 8000, Interno: 80}},
	} {
		got, ok := puertoCompose(c.entrada)
		if !ok || got != c.want {
			t.Errorf("%v: %+v %v, quería %+v", c.entrada, got, ok, c.want)
		}
	}
}

func TestLeerComposeYDevcontainerPorRuta(t *testing.T) {
	dir := repoDe(t, map[string]string{
		"compose.yaml":                    "services:\n  web:\n    image: nginx\n    ports: [\"8080:80\"]\n",
		".devcontainer/devcontainer.json": `{"image": "node:20", "forwardPorts": [3000], "postCreateCommand": "npm ci"}`,
	})
	c, err := LeerCompose(dir, []string{"compose.yaml"})
	if err != nil || len(c.Servicios) != 1 || c.Servicios[0].Puertos[0].Interno != 80 {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := LeerCompose(dir, []string{"../fuera.yaml"}); err == nil {
		t.Error("un compose fuera del repo no se lee")
	}
	if _, err := LeerCompose(dir, []string{"no-esta.yaml"}); err == nil {
		t.Error("un compose ausente es un error")
	}
	dc, _, err := LeerDevcontainer(dir, ".devcontainer/devcontainer.json")
	if err != nil || dc.Imagen != "node:20" || len(dc.Puertos) != 1 || len(dc.Preparar) != 1 {
		t.Fatalf("%+v %v", dc, err)
	}
	if _, _, err := LeerDevcontainer(dir, ".devcontainer/otro.json"); !errors.Is(err, errNoHay) {
		t.Errorf("ausente: %v", err)
	}
}

func TestInterpolarComoCompose(t *testing.T) {
	vars := map[string]string{"A": "1", "VACIA": ""}
	busca := func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	for entrada, want := range map[string]string{
		"${A}:${A}":         "1:1",
		"$A:80":             "1:80",
		"${NO}:80":          ":80",
		"${NO:-8080}:80":    "8080:80",
		"${NO-8080}:80":     "8080:80",
		"${A:-9}:80":        "1:80",
		"${VACIA:-9}:80":    "9:80", // «:-» también cubre el valor vacío
		"${VACIA-9}:80":     ":80",  // «-» solo lo no definido
		"${A:+si}:${NO:+x}": "si:",
		"$$A:80":            "$A:80",
		"${NO:?falta}:80":   ":80",
	} {
		if got := interpolar(entrada, busca); got != want {
			t.Errorf("%q: %q, quería %q", entrada, got, want)
		}
	}
	// Sin entorno solo cuentan los valores por defecto.
	if got := interpolar("${A:-5}:${A}", nil); got != "5:" {
		t.Errorf("sin entorno: %q", got)
	}
}

func TestPuertoSinResolverSeConservaEnElCompose(t *testing.T) {
	dir := t.TempDir()
	yaml := "services:\n  a:\n    image: busybox\n    ports: [\"${P}:${P}\", \"8080:80\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LeerCompose(dir, []string{"compose.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	p := c.Servicios[0].Puertos
	if len(p) != 2 || !p[0].SinResolver || p[1].SinResolver || p[1].Interno != 80 {
		t.Fatalf("puertos: %+v", p)
	}
	// Con la variable definida se interpreta.
	c, err = LeerComposeEnv(dir, []string{"compose.yaml"}, map[string]string{"P": "4000"})
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Servicios[0].Puertos; len(p) != 2 || p[0].SinResolver || p[0].Interno != 4000 || p[0].Publicado != 4000 {
		t.Fatalf("puertos con env: %+v", p)
	}
	// Un servicio con solo una entrada sin resolver sigue "publicando": no desaparece de la app propuesta.
	if got := c.Servicios[0].puertoInterno(); got != 4000 {
		t.Errorf("puertoInterno: %d", got)
	}
}
