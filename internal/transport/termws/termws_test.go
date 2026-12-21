package termws

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

func TestTerminalPorWebSocket(t *testing.T) {
	g := pty.NuevoGestor(nil)
	term, err := g.Crear(pty.Opciones{ID: "t1", Cmd: []string{"bash", "--norc", "--noprofile"},
		Env: []string{"PATH=" + os.Getenv("PATH"), "TERM=xterm-256color", "LANG=C.UTF-8"}})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	mux := http.NewServeMux()
	Registrar(mux, g)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/terminales/t1/ws"
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	tam, _ := json.Marshal(control{Tipo: "tam", Cols: 150, Rows: 40})
	_ = conn.Write(ctx, websocket.MessageText, tam)
	_ = conn.Write(ctx, websocket.MessageBinary, []byte("stty size; echo HOLA-$((2*21)); exit 7\n"))

	var salida bytes.Buffer
	var fin control
	for {
		tipo, datos, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if tipo == websocket.MessageBinary {
			salida.Write(datos)
		} else {
			_ = json.Unmarshal(datos, &fin)
		}
	}
	if !strings.Contains(salida.String(), "40 150") || !strings.Contains(salida.String(), "HOLA-42") {
		t.Fatalf("salida: %q", salida.String())
	}
	if fin.Tipo != "fin" || fin.Codigo != 7 {
		t.Fatalf("control de fin: %+v", fin)
	}

	// Lista y 404.
	res, _ := http.Get(srv.URL + "/api/terminales")
	var infos []pty.Info
	_ = json.NewDecoder(res.Body).Decode(&infos)
	if len(infos) != 1 || infos[0].Viva {
		t.Fatalf("lista: %+v", infos)
	}
	res, _ = http.Get(srv.URL + "/api/terminales/nada/ws")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("404 esperado: %d", res.StatusCode)
	}
}

func TestOrigenAjenoRechazado(t *testing.T) {
	g := pty.NuevoGestor(nil)
	term, _ := g.Crear(pty.Opciones{ID: "t1", Cmd: []string{"sleep", "5"}, Env: []string{"PATH=" + os.Getenv("PATH")}})
	defer term.Terminar(time.Second)
	mux := http.NewServeMux()
	Registrar(mux, g)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := http.Header{"Origin": []string{"https://evil.example"}}
	_, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/terminales/t1/ws", &websocket.DialOptions{HTTPHeader: h})
	if err == nil {
		t.Fatal("un origen ajeno no debe abrir una terminal")
	}
}

// estadoPor consulta GET /api/terminales y devuelve el estado de la terminal id.
func estadoPor(t *testing.T, url, id string) pty.Info {
	t.Helper()
	res, err := http.Get(url + "/api/terminales")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var infos []pty.Info
	if err := json.NewDecoder(res.Body).Decode(&infos); err != nil {
		t.Fatal(err)
	}
	for _, i := range infos {
		if i.ID == id {
			return i
		}
	}
	t.Fatalf("la terminal %s no está en el listado", id)
	return pty.Info{}
}

// hasta sondea la API hasta que cond se cumple.
func hasta(t *testing.T, url, id, que string, cond func(pty.Info) bool) pty.Info {
	t.Helper()
	fin := time.Now().Add(8 * time.Second)
	var i pty.Info
	for time.Now().Before(fin) {
		i = estadoPor(t, url, id)
		if cond(i) {
			return i
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("esperando %s; estado: %+v", que, i.Estado)
	return i
}

func entornoMin() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "TERM=xterm-256color", "LANG=C.UTF-8"}
}

// Un script emite OSC 7501 (idle → working → blocked:kind=permission → done) en una
// PTY real, un paso por cada línea que recibe, y la API y el WebSocket reflejan cada paso.
func TestEstadoDelAgentePorOSC7501(t *testing.T) {
	g := pty.NuevoGestor(nil)
	script := `for e in 'state=idle:app=claude-code' 'state=working:app=claude-code' \
  'state=blocked:app=claude-code:kind=permission:msg=YXBwcm92ZSBXcml0ZTogbm90YS50eHQ=' 'state=done:app=claude-code'; do
  printf '\033]7501;%s\033\\' "$e"
  read -r _
done
printf '\033]7501;state=clear\007'
read -r _`
	term, err := g.Crear(pty.Opciones{ID: "ag", Cmd: []string{"bash", "--norc", "--noprofile", "-c", script}, Env: entornoMin()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	mux := http.NewServeMux()
	Registrar(mux, g)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Un WebSocket escucha los cambios de estado.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/terminales/ag/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	vistos := make(chan string, 32)
	go func() {
		for {
			tipo, datos, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if tipo != websocket.MessageText {
				continue
			}
			var m control
			if json.Unmarshal(datos, &m) == nil && m.Tipo == "estado" && m.Estado != nil {
				vistos <- m.Estado.Agente + "|" + m.Estado.Motivo + "|" + m.Estado.Detalle
			}
		}
	}()

	pasos := []struct{ agente, motivo, detalle string }{
		{"idle", "", ""},
		{"working", "", ""},
		{"blocked", "permission", "approve Write: nota.txt"},
		{"done", "", ""},
		{"", "", ""},
	}
	for i, p := range pasos {
		got := hasta(t, srv.URL, "ag", p.agente, func(i pty.Info) bool {
			return i.Estado.Agente == p.agente && i.Estado.Motivo == p.motivo && i.Estado.Detalle == p.detalle &&
				(p.agente == "" || i.Estado.App == "claude-code")
		})
		if got.Estado.Desde.IsZero() {
			t.Fatalf("paso %d sin Desde", i)
		}
		// El WebSocket vio el mismo paso.
		esperado := p.agente + "|" + p.motivo + "|" + p.detalle
		fin := time.After(5 * time.Second)
	espera:
		for {
			select {
			case v := <-vistos:
				if v == esperado {
					break espera
				}
			case <-fin:
				t.Fatalf("el WebSocket no emitió el estado %q", esperado)
			}
		}
		_ = term.Escribir([]byte("\n")) // el script pasa al siguiente
	}
}

// `sleep 2` en una shell: la API muestra el comando corriendo y luego terminado.
func TestComandoEnPrimerPlanoPorAPI(t *testing.T) {
	if !sensor.SoportaPrimerPlano {
		t.Skip("el proceso en primer plano solo se averigua en Linux")
	}
	g := pty.NuevoGestor(nil)
	term, err := g.Crear(pty.Opciones{ID: "sh", Cmd: []string{"bash", "--norc", "--noprofile", "-i"}, Env: entornoMin(), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	mux := http.NewServeMux()
	Registrar(mux, g)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	if e := estadoPor(t, srv.URL, "sh").Estado; e.Comando != "" || e.Fase != "" {
		t.Fatalf("la shell libre no es un comando: %+v", e)
	}
	_ = term.Escribir([]byte("sleep 2\n"))
	corriendo := hasta(t, srv.URL, "sh", "sleep corriendo", func(i pty.Info) bool {
		return i.Estado.Comando == "sleep" && i.Estado.Fase == sensor.FaseCorriendo
	})
	if corriendo.Estado.Largo {
		t.Fatal("2 s no es un comando largo")
	}
	hasta(t, srv.URL, "sh", "sleep terminado", func(i pty.Info) bool {
		return i.Estado.Comando == "sleep" && i.Estado.Fase == sensor.FaseTermino
	})
}

// Con un umbral configurable, un comando que lo supera cuenta como largo.
func TestComandoLargoConUmbralConfigurable(t *testing.T) {
	if !sensor.SoportaPrimerPlano {
		t.Skip("el proceso en primer plano solo se averigua en Linux")
	}
	g := pty.NuevoGestor(nil)
	g.Largo = time.Second
	term, err := g.Crear(pty.Opciones{ID: "sh", Cmd: []string{"bash", "--norc", "--noprofile", "-i"}, Env: entornoMin(), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	mux := http.NewServeMux()
	Registrar(mux, g)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	_ = term.Escribir([]byte("sleep 2.5\n"))
	hasta(t, srv.URL, "sh", "comando largo terminado", func(i pty.Info) bool {
		return i.Estado.Fase == sensor.FaseTermino && i.Estado.Largo
	})
}
