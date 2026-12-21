package proveedor

import (
	"reflect"
	"strings"
	"testing"
)

func TestParsearVariables(t *testing.T) {
	casos := []struct {
		nombre string
		in     string
		quiero map[string]string
	}{
		{"vacío", "  \n", map[string]string{}},
		{"json", `{"variables":{"A":"1","B":"dos palabras"}}`, map[string]string{"A": "1", "B": "dos palabras"}},
		{"json con espacios y BOM", "\xef\xbb\xbf \n{\"variables\":{\"A\":\"1\"}}\n", map[string]string{"A": "1"}},
		{"texto simple", "A=1\nB=dos\n", map[string]string{"A": "1", "B": "dos"}},
		{"CRLF, comentarios y export", "# cabecera\r\nexport A=1\r\n\r\nB = x\r\n", map[string]string{"A": "1", "B": "x"}},
		{"comillas dobles", `A="uno dos"` + "\n" + `B="l1\nl2 \"q\" \\ \$"` + "\n", map[string]string{"A": "uno dos", "B": "l1\nl2 \"q\" \\ $"}},
		{"comillas simples literales", `A='a\nb $X'`, map[string]string{"A": `a\nb $X`}},
		{"comentario en línea", "A=valor # nota\nB=a#b\n", map[string]string{"A": "valor", "B": "a#b"}},
		{"valor vacío y con =", "A=\nURL=postgres://u:p@h/db?x=1\n", map[string]string{"A": "", "URL": "postgres://u:p@h/db?x=1"}},
		{"el último gana", "A=1\nA=2\n", map[string]string{"A": "2"}},
	}
	for _, c := range casos {
		got, err := ParsearVariables([]byte(c.in))
		if err != nil {
			t.Errorf("%s: %v", c.nombre, err)
			continue
		}
		if !reflect.DeepEqual(got, c.quiero) {
			t.Errorf("%s: %v, quiero %v", c.nombre, got, c.quiero)
		}
	}
}

func TestParsearVariablesRechaza(t *testing.T) {
	for nombre, in := range map[string]string{
		"sin igual":          "ESTO\n",
		"nombre con dígito":  "1A=x\n",
		"nombre con guion":   "A-B=x\n",
		"comilla sin cerrar": `A="x` + "\n",
		"json sin variables": `{"x":1}`,
		"json roto":          `{"variables":`,
		"json nombre malo":   `{"variables":{"A B":"1"}}`,
		"dos documentos":     `{"variables":{}}{"variables":{}}`,
	} {
		if _, err := ParsearVariables([]byte(in)); err == nil {
			t.Errorf("%s: esperaba error", nombre)
		}
	}
}

func TestParsearVariablesIndicaLaLinea(t *testing.T) {
	_, err := ParsearVariables([]byte("A=1\nB=2\nmal\n"))
	if err == nil || !strings.Contains(err.Error(), "línea 3") {
		t.Fatalf("esperaba la línea 3, llegó %v", err)
	}
}
