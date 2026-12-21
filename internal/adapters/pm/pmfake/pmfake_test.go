package pmfake

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/antoniojosev/pm/client"
)

// El falso debe rechazar lo que el pm real rechaza; si no, un test del adaptador
// pasaría con peticiones que el daemon de verdad devolvería con un 400.

func estado(t *testing.T, err error) int {
	t.Helper()
	var ae *client.Error
	if !errors.As(err, &ae) {
		t.Fatalf("se esperaba un *client.Error, llegó %v", err)
	}
	return ae.Status
}

func TestRunValidaComoPm(t *testing.T) {
	c := Nuevo(t).Cliente()
	ctx := context.Background()
	dir := t.TempDir()
	base := client.RunSpec{Name: "api", Dir: dir, Cmd: []string{"x"}}
	malos := map[string]client.RunSpec{
		"nombre con barra":    {Name: "a/b", Dir: dir, Cmd: []string{"x"}},
		"dir relativo":        {Name: "a", Dir: "rel", Cmd: []string{"x"}},
		"sin cmd":             {Name: "a", Dir: dir},
		"env reservada":       {Name: "a", Dir: dir, Cmd: []string{"x"}, Env: map[string]string{"PM_OWNER": "x"}},
		"env con guion":       {Name: "a", Dir: dir, Cmd: []string{"x"}, Env: map[string]string{"A-B": "x"}},
		"limits con compose":  {Name: "a", Dir: dir, Cmd: []string{"x"}, Compose: &client.Compose{Project: "p"}, Limits: client.Limits{CPU: "50%"}},
		"owner con barra":     {Name: "a", Dir: dir, Cmd: []string{"x"}, Owner: "amnesia/a/b"},
		"log relativo":        {Name: "a", Dir: dir, Cmd: []string{"x"}, Log: "x.log"},
		"nombre de 65 letras": {Name: string(make([]byte, 65)), Dir: dir, Cmd: []string{"x"}},
	}
	for n, sp := range malos {
		if _, err := c.Run(ctx, sp); err == nil || estado(t, err) != 400 {
			t.Errorf("%s: se esperaba un 400, llegó %v", n, err)
		}
	}
	if _, err := c.Run(ctx, base); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Run(ctx, base); err == nil || estado(t, err) != 400 {
		t.Errorf("un nombre en uso es un 400: %v", err)
	}
}

func TestRutasYArriendosComoPm(t *testing.T) {
	c := Nuevo(t).Cliente()
	ctx := context.Background()
	if _, err := c.Routes.Add(ctx, client.RouteRequest{Host: "pm.localhost", Port: 80}); err == nil || estado(t, err) != 400 {
		t.Errorf("pm.localhost es del dashboard: %v", err)
	}
	if _, err := c.Routes.Add(ctx, client.RouteRequest{Host: "x.example.com", Port: 80}); err == nil || estado(t, err) != 400 {
		t.Errorf("solo .localhost: %v", err)
	}
	if _, err := c.Routes.Add(ctx, client.RouteRequest{Host: "X.localhost", Port: 3000, Owner: "o"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Routes.Add(ctx, client.RouteRequest{Host: "x.localhost", Port: 3000}); err != nil {
		t.Errorf("repetir con el mismo puerto está bien: %v", err)
	}
	if _, err := c.Routes.Add(ctx, client.RouteRequest{Host: "x.localhost", Port: 3001}); err == nil || estado(t, err) != http.StatusConflict {
		t.Errorf("otro puerto es un 409: %v", err)
	}
	if err := c.Routes.Remove(ctx, "nada.localhost"); err == nil || estado(t, err) != http.StatusNotFound {
		t.Errorf("borrar una ruta que no existe es un 404: %v", err)
	}
	if err := c.Leases.Delete(ctx, "l-no-existe"); err == nil || estado(t, err) != 400 {
		t.Errorf("soltar un arriendo desconocido es un 400: %v", err)
	}
	a, err := c.Leases.Create(ctx, client.LeaseRequest{Owner: "o", Count: 2})
	if err != nil || len(a.Ports) != 2 || a.Ports[0] != 20000 {
		t.Fatalf("arriendo: %+v %v", a, err)
	}
	b, _ := c.Leases.Create(ctx, client.LeaseRequest{Owner: "p", Count: 1, Prefer: a.Ports[0]})
	if b.Ports[0] == a.Ports[0] || b.Ports[0] == a.Ports[1] {
		t.Errorf("dos arriendos no comparten puertos: %v %v", a.Ports, b.Ports)
	}
	if res, err := c.Owners.Delete(ctx, "O"); err != nil || len(res.LeasesReleased) != 1 {
		t.Errorf("borrar el dueño suelta sus arriendos, sin distinguir mayúsculas: %+v %v", res, err)
	}
	if rs, _ := c.Routes.List(ctx); len(rs) != 0 {
		t.Errorf("borrar el dueño borra sus rutas: %+v", rs)
	}
}

func TestOpcionesSimulanUnPmAntiguo(t *testing.T) {
	s := Nuevo(t, Opciones{SinPS: true, SinRutas: true})
	c := s.Cliente()
	ctx := context.Background()
	if _, err := c.PS(ctx); err == nil || estado(t, err) != 404 {
		t.Errorf("PS: %v", err)
	}
	if _, err := c.Routes.List(ctx); err == nil || estado(t, err) != 404 {
		t.Errorf("Routes.List: %v", err)
	}
	if v, err := c.Version(ctx); err != nil || v.Version != "0.2.1" {
		t.Errorf("Version: %+v %v", v, err)
	}
}
