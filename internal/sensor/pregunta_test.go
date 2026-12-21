package sensor

import (
	"bytes"
	"encoding/base64"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestElParserReconoceLaPreguntaPeroNoSuRespuesta(t *testing.T) {
	var p Parser
	evs := p.Alimentar([]byte("antes\x1b]7600;?\x1b\\despues"))
	if len(evs) != 1 || evs[0].Tipo != Consulta7600 {
		t.Fatalf("la pregunta no se reconoció: %+v", evs)
	}
	// Con BEL como terminador también (xterm lo admite).
	if evs := p.Alimentar([]byte("\x1b]7600;?\x07")); len(evs) != 1 || evs[0].Tipo != Consulta7600 {
		t.Fatalf("pregunta con BEL: %+v", evs)
	}
	// La respuesta (que un eco puede devolver) no es una pregunta: no hay bucle.
	if evs := p.Alimentar(CodificarRespuesta7600(ContextoPregunta{Terminal: "t"})); len(evs) != 0 {
		t.Fatalf("la respuesta se tomó por una pregunta: %+v", evs)
	}
	// Partida entre dos lecturas.
	if evs := p.Alimentar([]byte("\x1b]76")); len(evs) != 0 {
		t.Fatalf("%+v", evs)
	}
	if evs := p.Alimentar([]byte("00;?\x1b\\")); len(evs) != 1 || evs[0].Tipo != Consulta7600 {
		t.Fatalf("pregunta partida: %+v", evs)
	}
}

func TestElSensorAvisaDeLaPreguntaYNoLaContesta(t *testing.T) {
	s, r := nuevoDePrueba(0)
	var preguntas, respuestas atomic.Int32
	s.AlPreguntar = func() { preguntas.Add(1) }
	s.Responder = func([]byte) { respuestas.Add(1) }
	s.Alimentar([]byte("\x1b]7600;?\x1b\\\x1b[c"))
	if preguntas.Load() != 1 || respuestas.Load() != 0 {
		t.Fatalf("preguntas %d, respuestas del sensor %d (DA1 y 7600 no las contesta el sensor)", preguntas.Load(), respuestas.Load())
	}
	// Una pregunta pegada a la anterior no genera trabajo: quien la repite sin parar no tumba al daemon.
	s.Alimentar([]byte("\x1b]7600;?\x1b\\"))
	if preguntas.Load() != 1 {
		t.Fatalf("se atendió una pregunta repetida al instante: %d", preguntas.Load())
	}
	r.avanzar(entrePreguntas + time.Millisecond)
	s.Alimentar([]byte("\x1b]7600;?\x1b\\"))
	if preguntas.Load() != 2 {
		t.Fatalf("no se atendió la pregunta tras el intervalo: %d", preguntas.Load())
	}
}

func TestRespuestaIdaYVuelta(t *testing.T) {
	c := ContextoPregunta{
		Host: "h", Terminal: "t-1", Tarjeta: &TarjetaPregunta{ID: "ACME-142", Titulo: "Login", Tablero: "acme"},
		Hilo: &HiloPregunta{ID: "h1", Nombre: "Pagos"}, Texto: "hola ñandú\nsegunda línea", MCP: "http://127.0.0.1:9810/mcp-admin", Permiso: AlcanceCompleto,
	}
	b := CodificarRespuesta7600(c)
	if !bytes.HasPrefix(b, []byte("\x1b]7600;v=1;ctx=")) || !bytes.HasSuffix(b, []byte("\x1b\\")) {
		t.Fatalf("formato: %q", b)
	}
	// Llega mezclada con otras cosas (la respuesta a DA1 de la terminal).
	leido := append([]byte("\x1b[?62;c"), b...)
	got, ok, completa := Respuesta7600(leido)
	if !ok || !completa || got.Terminal != "t-1" || got.Tarjeta == nil || got.Tarjeta.ID != "ACME-142" || got.Hilo.Nombre != "Pagos" || got.Texto != c.Texto || got.MCP != c.MCP || got.Permiso != AlcanceCompleto {
		t.Fatalf("ida y vuelta: ok=%v completa=%v %+v", ok, completa, got)
	}
	// A medias no está completa.
	if _, ok, completa := Respuesta7600(b[:len(b)-3]); ok || completa {
		t.Fatalf("a medias: ok=%v completa=%v", ok, completa)
	}
	// Versión que no se entiende: completa pero no usable.
	raro := []byte("\x1b]7600;v=2;ctx=" + base64.StdEncoding.EncodeToString([]byte(`{"texto":"x"}`)) + "\x1b\\")
	if _, ok, completa := Respuesta7600(raro); ok || !completa {
		t.Fatalf("v=2: ok=%v completa=%v", ok, completa)
	}
}

func TestRespuestaMinimaNoLlevaMCPNiHilo(t *testing.T) {
	b := CodificarRespuesta7600(ContextoPregunta{Host: "h", Terminal: "t", Texto: "x", Permiso: AlcanceMinimo})
	cuerpo := strings.TrimSuffix(strings.TrimPrefix(string(b), "\x1b]7600;v=1;ctx="), "\x1b\\")
	raw, err := base64.StdEncoding.DecodeString(cuerpo)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "mcp") || !strings.Contains(string(raw), `"hilo":null`) || !strings.Contains(string(raw), `"tarjeta":null`) {
		t.Fatalf("JSON: %s", raw)
	}
}

func TestLaRespuestaGrandeSeRecortaSinPartirUnCaracter(t *testing.T) {
	b := CodificarRespuesta7600(ContextoPregunta{Terminal: "t", Texto: strings.Repeat("ñ", 20000), Permiso: AlcanceCompleto})
	got, ok, _ := Respuesta7600(b)
	if !ok || !utf8.ValidString(got.Texto) || !strings.HasSuffix(got.Texto, "…") {
		t.Fatalf("texto recortado inválido (ok=%v, %d bytes)", ok, len(got.Texto))
	}
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(string(b), "\x1b]7600;v=1;ctx="), "\x1b\\"))
	if len(raw) > MaxContexto {
		t.Fatalf("el JSON pasa del tope: %d", len(raw))
	}
}

func TestRespuestaDA1(t *testing.T) {
	for _, c := range []struct {
		in   string
		hay  bool
		nota string
	}{
		{"\x1b[?62;4c", true, "xterm"},
		{"\x1b[?1;2c", true, "vt100"},
		{"xx\x1b[?6c", true, "con basura delante"},
		{"\x1b[?62;4", false, "a medias"},
		{"\x1b[6n", false, "otra cosa"},
		{"\x1b[?25h", false, "modo privado que no es DA1"},
	} {
		if TieneRespuestaDA1([]byte(c.in)) != c.hay {
			t.Errorf("%s: %q", c.nota, c.in)
		}
	}
}

func TestEsRemoto(t *testing.T) {
	for n, quiere := range map[string]bool{
		"ssh": true, "mosh": true, "mosh-client": true, "docker": true, "podman": true, "kubectl": true,
		"/usr/bin/ssh": true, "SSH": true,
		"bash": false, "zsh": false, "claude": false, "sshd": false, "": false, "make": false,
	} {
		if EsRemoto(n) != quiere {
			t.Errorf("EsRemoto(%q) = %v", n, !quiere)
		}
	}
}

// El destino no deja pasar nada que Tachar tocaría ni nada con «=»: no hay forma de
// que un secreto de la línea de comando llegue a la etiqueta.
func TestDestinoRemotoNuncaLlevaSecretos(t *testing.T) {
	lineas := []string{
		"docker exec --env API_TOKEN=s3cr3t web-1 sh",
		"docker exec --env=API_TOKEN=s3cr3t web-1 sh",
		"podman exec --env PASSWORD=hunter2 db sh",
		"docker exec -e SECRET=abc -it web-1 sh",
		"kubectl --token s3cr3t exec api-1",
		"kubectl exec --token abc123 -n prod pod/api-1",
		"ssh -o ProxyCommand=x token=abc host",
		"docker login --password hunter2 registro",
		"docker exec API_KEY=x",
	}
	for _, l := range lineas {
		prog, _, _ := strings.Cut(l, " ")
		d := DestinoRemoto(prog, l)
		if strings.Contains(d, "=") || strings.Contains(d, "s3cr3t") || strings.Contains(d, "hunter2") || strings.Contains(d, "abc") || Tachar(d) != d {
			t.Errorf("DestinoRemoto(%q) = %q: lleva algo que parece un secreto", l, d)
		}
	}
}

func TestRemotoDelGrupo(t *testing.T) {
	if _, ok := RemotoDelGrupo([]Proceso{{1, "bash"}, {2, "make"}}); ok {
		t.Fatal("un grupo sin ssh no es remoto")
	}
	m, ok := RemotoDelGrupo([]Proceso{{1, "python3"}, {2, "ssh"}, {3, "kubectl"}})
	if !ok || m.PID != 2 {
		t.Fatalf("debía ser el ssh: %+v ok=%v", m, ok)
	}
	if _, ok := RemotoDelGrupo(nil); ok {
		t.Fatal("sin miembros no es remoto")
	}
}

func TestDestinoRemoto(t *testing.T) {
	for _, c := range []struct{ nombre, linea, quiere string }{
		{"ssh", "ssh qa-server", "qa-server"},
		{"ssh", "ssh deploy@QA-Server.example.com", "qa-server.example.com"},
		{"ssh", "ssh -p 2222 -i /home/x/.ssh/id deploy@web1 uptime", "web1"},
		{"ssh", "ssh -o StrictHostKeyChecking=no -J bastion web2", "web2"},
		{"ssh", "ssh -P etiqueta-de-sesion web3", "web3"}, // -P (OpenSSH 9.2+) lleva una etiqueta de tag
		{"ssh", "ssh -tt -l root db1", "db1"},
		{"ssh", "ssh ssh://ana@host9", "host9"},
		{"ssh", "ssh", ""},
		{"ssh", "ssh -V", ""},
		{"ssh", "/bin/sh /tmp/x/ssh qa-server", "qa-server"}, // un script con ese nombre
		{"mosh", "mosh ana@edge1", "edge1"},
		{"mosh-client", "mosh-client 192.0.2.7 60001", "192.0.2.7"},
		{"docker", "docker exec -it web-1 sh", "web-1"},
		{"docker", "docker exec -e A=b -u root web-2 bash", "web-2"},
		{"docker", "docker -H tcp://10.0.0.1:2375 exec -it web-3 sh", "web-3"},
		{"docker", "docker compose exec api sh", "api"},
		{"docker", "docker run -it --rm alpine sh", "alpine"},
		{"podman", "podman exec -it cache redis-cli", "cache"},
		{"kubectl", "kubectl exec -it pod/api-7d9 -n prod -- sh", "api-7d9"},
		{"kubectl", "kubectl exec -n prod api-1 -c app -- sh", "api-1"},
		{"kubectl", "kubectl get pods", "pods"},
		{"kubectl", "kubectl", ""},
		{"ssh", "otra cosa distinta", ""},
		{"ssh", "ssh \x1b[31mmalo\x1b[0m", ""}, // un destino con controles no pasa: se cae al nombre del programa
		// Opción larga con el valor aparte: el valor no es el destino.
		{"docker", "docker exec --env API_TOKEN=s3cr3t web-1 sh", "web-1"},
		{"podman", "podman exec --env PASSWORD=hunter2 db sh", "db"},
		{"docker", "docker exec --user root web-1 sh", "web-1"},
		{"docker", "docker exec --workdir /srv --env A=b web-4 sh", "web-4"},
		{"docker", "docker exec -v /a:/b -p 80:80 web-5 sh", "web-5"},
		{"docker", "docker run --rm -it --name tmp alpine sh", "alpine"},
		{"docker", "docker --context remoto exec -it web-6 sh", "web-6"},
		{"kubectl", "kubectl exec --namespace prod api-1 -- sh", "api-1"},
		{"kubectl", "kubectl --token s3cr3t exec api-1", "api-1"},
		{"kubectl", "kubectl exec --stdin --tty api-2 -- sh", "api-2"},
		{"mosh", "mosh --ssh ssh edge2", "edge2"},
		// Si el destino no tiene forma de host, o es un secreto, no se usa.
		{"docker", "docker exec -e=TOKEN=x", ""},
		{"docker", "docker exec TOKEN=x web-1", ""},
		{"kubectl", "kubectl exec --token=abc api-1 -- sh", "api-1"},
		{"ssh", "ssh -o Foo=bar password=hunter2", ""},
		{"docker", "docker exec -it sk-abcdefgh12345678 sh", ""},
		{"ssh", "ssh bad;host", ""},
	} {
		if got := DestinoRemoto(c.nombre, c.linea); got != c.quiere {
			t.Errorf("DestinoRemoto(%q, %q) = %q, quería %q", c.nombre, c.linea, got, c.quiere)
		}
	}
}
