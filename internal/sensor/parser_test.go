package sensor

import (
	"reflect"
	"strings"
	"testing"
)

func tipos(evs []Evento) []TipoEvento {
	var out []TipoEvento
	for _, e := range evs {
		out = append(out, e.Tipo)
	}
	return out
}

func TestParserSenales(t *testing.T) {
	casos := []struct {
		nombre string
		in     string
		quiero []Evento
	}{
		{"estado con ST", "\x1b]7501;state=idle:app=claude-code\x1b\\",
			[]Evento{{Tipo: Estado7501, Campos: map[string]string{"state": "idle", "app": "claude-code"}}}},
		{"estado con BEL", "\x1b]7501;state=working\x07",
			[]Evento{{Tipo: Estado7501, Campos: map[string]string{"state": "working"}}}},
		{"msg con relleno base64", "\x1b]7501;state=blocked:kind=permission:msg=YWJjZA==\x1b\\",
			[]Evento{{Tipo: Estado7501, Campos: map[string]string{"state": "blocked", "kind": "permission", "msg": "YWJjZA=="}}}},
		{"consulta", "\x1b]7501;?\x1b\\", []Evento{{Tipo: Consulta7501}}},
		{"título 0", "\x1b]0;Claude Code\x07", []Evento{{Tipo: Titulo, Texto: "Claude Code"}}},
		{"título 2", "\x1b]2;otro\x1b\\", []Evento{{Tipo: Titulo, Texto: "otro"}}},
		{"campana suelta", "hola\x07", []Evento{{Tipo: Campana}}},
		{"133 A", "\x1b]133;A\x07", []Evento{{Tipo: MarcaShell, Marca: 'A'}}},
		{"133 B", "\x1b]133;B\x07", []Evento{{Tipo: MarcaShell, Marca: 'B'}}},
		{"133 C", "\x1b]133;C\x07", []Evento{{Tipo: MarcaShell, Marca: 'C'}}},
		{"133 D con código", "\x1b]133;D;130\x07", []Evento{{Tipo: MarcaShell, Marca: 'D', Codigo: 130, TieneCodigo: true}}},
		{"133 D con parámetros extra", "\x1b]133;D;2;aid=1\x07", []Evento{{Tipo: MarcaShell, Marca: 'D', Codigo: 2, TieneCodigo: true}}},
		{"133 D sin código", "\x1b]133;D\x07", []Evento{{Tipo: MarcaShell, Marca: 'D'}}},
		{"133 marca desconocida", "\x1b]133;Z\x07", nil},
		{"OSC ajeno", "\x1b]52;c;aGk=\x07\x1b]8;;http://x\x1b\\", nil},
		{"BEL que termina OSC no es campana", "\x1b]0;t\x07", []Evento{{Tipo: Titulo, Texto: "t"}}},
		{"consultas que el sensor no reconoce", "\x1b[c\x1b[0c\x1b[>c\x1b[6n\x1b]11;?\x1b\\\x1b]10;?\x07", nil},
		{"CSI y SGR no molestan", "\x1b[31mrojo\x1b[0m \x1b[2J", nil},
		{"BEL dentro de DCS/APC se ignora", "\x1bPq#0;2;0;0;0\x07\x1b\\\x1b_Gi=1;AAAA\x07\x1b\\", nil},
		{"7501 sin state", "\x1b]7501;app=x\x07", nil},
		{"varias seguidas", "\x1b]7501;state=idle\x07\x07\x1b]133;A\x07",
			[]Evento{{Tipo: Estado7501, Campos: map[string]string{"state": "idle"}}, {Tipo: Campana}, {Tipo: MarcaShell, Marca: 'A'}}},
		{"ESC cancela el OSC y abre otro", "\x1b]0;mal\x1b]0;bien\x07", []Evento{{Tipo: Titulo, Texto: "bien"}}},
	}
	for _, c := range casos {
		var p Parser
		got := p.Alimentar([]byte(c.in))
		if !reflect.DeepEqual(got, c.quiero) {
			t.Errorf("%s: got %+v, quería %+v", c.nombre, got, c.quiero)
		}
	}
}

// Cualquier partición del flujo da el mismo resultado: una secuencia puede
// partirse entre dos lecturas de la PTY.
func TestParserIncrementalEnCualquierCorte(t *testing.T) {
	flujo := "ab\x07cd\x1b]7501;state=blocked:kind=permission:msg=YWJjZA==\x1b\\xx\x1b]0;t\x07\x1b]133;D;3\x07\x1b[31m\x1b]7501;?\x1b\\"
	var ref Parser
	quiero := ref.Alimentar([]byte(flujo))
	if len(quiero) != 5 {
		t.Fatalf("referencia: %+v", quiero)
	}
	for corte := 0; corte <= len(flujo); corte++ {
		var p Parser
		got := append(p.Alimentar([]byte(flujo[:corte])), p.Alimentar([]byte(flujo[corte:]))...)
		if !reflect.DeepEqual(got, quiero) {
			t.Fatalf("corte %d: got %+v", corte, got)
		}
	}
	// byte a byte
	var p Parser
	var got []Evento
	for i := 0; i < len(flujo); i++ {
		got = append(got, p.Alimentar([]byte{flujo[i]})...)
	}
	if !reflect.DeepEqual(got, quiero) {
		t.Fatalf("byte a byte: %+v", got)
	}
}

func TestParserNoRetieneNiCrece(t *testing.T) {
	var p Parser
	// Un OSC enorme se descarta entero y el siguiente se reconoce.
	enorme := "\x1b]0;" + strings.Repeat("x", 10*maxPayload) + "\x07"
	if evs := p.Alimentar([]byte(enorme)); len(evs) != 0 {
		t.Fatalf("OSC enorme: %+v", evs)
	}
	if cap(p.acum) > 2*maxPayload {
		t.Fatalf("el parser retuvo %d bytes", cap(p.acum))
	}
	if got := tipos(p.Alimentar([]byte("\x1b]0;ok\x07"))); !reflect.DeepEqual(got, []TipoEvento{Titulo}) {
		t.Fatalf("tras el enorme: %v", got)
	}
	// Texto normal sin escapes: ningún evento ni memoria.
	if evs := p.Alimentar([]byte(strings.Repeat("texto normal\r\n", 10000))); evs != nil {
		t.Fatalf("texto: %+v", evs)
	}
}
