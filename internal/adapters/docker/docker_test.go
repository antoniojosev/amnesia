package docker

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// falsoDocker sirve la API de Docker por un socket unix temporal.
func falsoDocker(t *testing.T, h http.Handler) string {
	t.Helper()
	// El límite de sun_path (~104 bytes) obliga a un directorio corto.
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

func TestContenedoresFiltraPorEtiqueta(t *testing.T) {
	var filtros string
	sock := falsoDocker(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
			w.Write([]byte("OK"))
		case "/containers/json":
			filtros = r.URL.Query().Get("filters")
			json.NewEncoder(w).Encode([]Contenedor{{
				ID: "abc123", Names: []string{"/nub-144-db-1"}, Image: "postgres:16", Command: "postgres",
				Labels: map[string]string{EtiquetaTarjeta: "nub-144"},
				Ports:  []Puerto{{IP: "0.0.0.0", PrivatePort: 5432, PublicPort: 15432, Type: "tcp"}, {PrivatePort: 9, Type: "tcp"}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	c, err := Nuevo("unix://" + sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Disponible(ctx); err != nil {
		t.Fatal(err)
	}
	cs, err := c.Contenedores(ctx, EtiquetaTarjeta+"=nub-144")
	if err != nil || len(cs) != 1 || cs[0].Nombre() != "nub-144-db-1" || cs[0].Ports[0].PublicPort != 15432 {
		t.Fatalf("%+v %v", cs, err)
	}
	var f map[string][]string
	if err := json.Unmarshal([]byte(filtros), &f); err != nil || f["label"][0] != "amnesia.tarjeta=nub-144" || f["status"][0] != "running" {
		t.Fatalf("filtros mal armados: %s", filtros)
	}
}

func TestErrorDelDaemonYSocketAusente(t *testing.T) {
	sock := falsoDocker(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "roto", http.StatusInternalServerError)
	}))
	c, _ := Nuevo(sock) // ruta pelada también vale
	if _, err := c.Contenedores(context.Background()); err == nil {
		t.Fatal("un 500 debe ser error")
	}
	// Socket que no existe: Disponible lo dice con ErrNoDisponible, sin pánico ni espera larga.
	c, _ = Nuevo("unix:///no/existe.sock")
	if err := c.Disponible(context.Background()); !errors.Is(err, ErrNoDisponible) {
		t.Fatalf("quería ErrNoDisponible: %v", err)
	}
}

func TestHostNoUnix(t *testing.T) {
	if _, err := Nuevo("tcp://10.0.0.1:2375"); !errors.Is(err, ErrNoDisponible) {
		t.Fatalf("tcp:// no se admite: %v", err)
	}
}

// marco arma un marco del flujo multiplexado de Docker.
func marco(flujo byte, texto string) []byte {
	b := make([]byte, 8, 8+len(texto))
	b[0] = flujo
	binary.BigEndian.PutUint32(b[4:], uint32(len(texto)))
	return append(b, texto...)
}

func TestLogsDesmultiplexaYPasaOpciones(t *testing.T) {
	var q url.Values
	sock := falsoDocker(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/abcdef123456/json":
			w.Write([]byte(`{"Config":{"Tty":false}}`))
		case "/containers/abcdef123456/logs":
			q = r.URL.Query()
			w.Write(marco(1, "2026-10-12T10:00:00.000000001Z uno\n"))
			w.Write(marco(2, "2026-10-12T10:00:01.000000001Z dos\ntres"))
			w.Write(marco(1, " cuatro\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	c, _ := Nuevo(sock)
	rc, err := c.Logs(context.Background(), "abcdef123456", OpcionesLogs{Cola: 50, Seguir: true, Marcas: true, Desde: time.Unix(1700000000, 500_000_000)})
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	quiero := "2026-10-12T10:00:00.000000001Z uno\n2026-10-12T10:00:01.000000001Z dos\ntres cuatro\n"
	if string(b) != quiero {
		t.Fatalf("log sin desmultiplexar bien:\n%q", b)
	}
	if q.Get("tail") != "50" || q.Get("follow") != "1" || q.Get("timestamps") != "1" || q.Get("stdout") != "1" || q.Get("stderr") != "1" || q.Get("since") != "1700000000.500" {
		t.Fatalf("parámetros: %v", q)
	}
}

func TestLogsConTTYVaSinCabeceras(t *testing.T) {
	sock := falsoDocker(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/abcdef123456/json":
			w.Write([]byte(`{"Config":{"Tty":true}}`))
		case "/containers/abcdef123456/logs":
			w.Write([]byte("hola\n"))
		}
	}))
	c, _ := Nuevo(sock)
	rc, err := c.Logs(context.Background(), "abcdef123456", OpcionesLogs{})
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if b, _ := io.ReadAll(rc); string(b) != "hola\n" {
		t.Fatalf("%q", b)
	}
}

func TestLogsRechazaIdsQueNoSonDeContenedor(t *testing.T) {
	c, _ := Nuevo("unix:///no/existe.sock")
	for _, id := range []string{"", "../etc", "abc", "ABCDEF123456", "abcdef123456/../json", "abcdef123456?x=1"} {
		if _, err := c.Logs(context.Background(), id, OpcionesLogs{}); err == nil {
			t.Errorf("el id %q debe rechazarse antes de tocar el socket", id)
		}
	}
}

func TestLogsErrorDelDaemon(t *testing.T) {
	sock := falsoDocker(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/abcdef123456/json" {
			w.Write([]byte(`{"Config":{}}`))
			return
		}
		http.Error(w, "no", http.StatusNotFound)
	}))
	c, _ := Nuevo(sock)
	if _, err := c.Logs(context.Background(), "abcdef123456", OpcionesLogs{}); err == nil {
		t.Fatal("un 404 de logs debe ser error")
	}
}

func TestLogsSeguirNoTieneTopeDeTiempoYSeCancela(t *testing.T) {
	parar := make(chan struct{})
	sock := falsoDocker(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/abcdef123456/json" {
			w.Write([]byte(`{"Config":{"Tty":true}}`))
			return
		}
		w.Write([]byte("uno\n"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-parar:
		}
	}))
	t.Cleanup(func() { close(parar) })
	c, _ := Nuevo(sock)
	ctx, cancel := context.WithCancel(context.Background())
	rc, err := c.Logs(ctx, "abcdef123456", OpcionesLogs{Seguir: true})
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(rc, buf); err != nil || string(buf) != "uno\n" {
		t.Fatalf("%q %v", buf, err)
	}
	cancel()
	if _, err := rc.Read(buf); err == nil {
		t.Fatal("tras cancelar el contexto la lectura debe fallar")
	}
}
