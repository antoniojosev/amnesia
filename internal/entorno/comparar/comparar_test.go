package comparar

import (
	"net/http"
	"strings"
	"testing"
)

func lado(estado int, tipo, cuerpo string) Lado {
	h := http.Header{}
	if tipo != "" {
		h.Set("Content-Type", tipo)
	}
	return Lado{Estado: estado, Cabeceras: h, Cuerpo: cuerpo, CuerpoTam: int64(len(cuerpo))}
}

func TestIgualesNoDifieren(t *testing.T) {
	r := Comparar(lado(200, "application/json; charset=utf-8", `{"a":1,"b":[1,2]}`), lado(200, "application/json", `{ "b": [1, 2], "a": 1.0 }`), Opciones{})
	if !r.Igual || r.Formato != FormatoJSON || len(r.Diferencias) != 0 {
		t.Fatalf("debían ser iguales (claves en otro orden, 1 y 1.0, espacios y charset): %+v", r)
	}
	if !strings.HasPrefix(r.Resumen, "Igual") {
		t.Fatalf("resumen: %q", r.Resumen)
	}
}

func TestJSONDiferenciasConRuta(t *testing.T) {
	base := lado(200, "application/json", `{"total":2,"items":[{"id":1,"nombre":"taza"},{"id":2,"nombre":"plato"}],"vieja":true,"x-y":1}`)
	rama := lado(200, "application/json", `{"total":3,"items":[{"id":1,"nombre":"taza grande"},{"id":2,"nombre":"plato"},{"id":3,"nombre":"vaso"}],"nueva":"si","x-y":2}`)
	r := Comparar(base, rama, Opciones{})
	if r.Igual || r.CuerpoIgual {
		t.Fatalf("debían diferir: %+v", r)
	}
	quiere := map[string]Diferencia{
		"$.total":           {Ruta: "$.total", Tipo: DifCambiado, Base: "2", Rama: "3"},
		"$.items[0].nombre": {Ruta: "$.items[0].nombre", Tipo: DifCambiado, Base: `"taza"`, Rama: `"taza grande"`},
		"$.items[2]":        {Ruta: "$.items[2]", Tipo: DifSoloRama, Rama: `{"id":3,"nombre":"vaso"}`},
		"$.vieja":           {Ruta: "$.vieja", Tipo: DifSoloBase, Base: "true"},
		"$.nueva":           {Ruta: "$.nueva", Tipo: DifSoloRama, Rama: `"si"`},
		`$["x-y"]`:          {Ruta: `$["x-y"]`, Tipo: DifCambiado, Base: "1", Rama: "2"},
	}
	if len(r.Diferencias) != len(quiere) {
		t.Fatalf("diferencias: %+v", r.Diferencias)
	}
	for _, d := range r.Diferencias {
		if q, ok := quiere[d.Ruta]; !ok || q != d {
			t.Errorf("diferencia inesperada %+v (quería %+v)", d, q)
		}
	}
	if !strings.Contains(r.Resumen, "6 puntos") {
		t.Fatalf("resumen: %q", r.Resumen)
	}
}

func TestJSONTipoDistintoYNull(t *testing.T) {
	r := Comparar(lado(200, "application/json", `{"a":null,"b":{"c":1},"d":"1"}`), lado(200, "application/json", `{"a":0,"b":[1],"d":1}`), Opciones{})
	if len(r.Diferencias) != 3 {
		t.Fatalf("null→0, objeto→lista y «1»→1 son cambios: %+v", r.Diferencias)
	}
	for _, d := range r.Diferencias {
		if d.Tipo != DifCambiado {
			t.Errorf("%+v", d)
		}
	}
	if r.Diferencias[0].Base != "null" {
		t.Errorf("el null debe verse: %+v", r.Diferencias[0])
	}
}

func TestIgnorarClavesYRutas(t *testing.T) {
	base := lado(200, "application/json", `{"id":1,"updated_at":"ayer","data":{"token":"a","n":1}}`)
	rama := lado(200, "application/json", `{"id":1,"updated_at":"hoy","data":{"token":"b","n":2}}`)
	r := Comparar(base, rama, Opciones{Ignorar: []string{"updated_at", "$.data.token"}})
	if len(r.Diferencias) != 1 || r.Diferencias[0].Ruta != "$.data.n" {
		t.Fatalf("solo debía quedar $.data.n: %+v", r.Diferencias)
	}
	r = Comparar(base, rama, Opciones{Ignorar: []string{"updated_at", "token", "n"}})
	if !r.Igual {
		t.Fatalf("con todo ignorado deben ser iguales: %+v", r)
	}
	// Un elemento de lista se ignora por su ruta con índice.
	r = Comparar(lado(200, "application/json", `[1,2]`), lado(200, "application/json", `[1,2,3]`), Opciones{Ignorar: []string{"$[2]"}})
	if !r.Igual {
		t.Fatalf("$[2] ignorado: %+v", r)
	}
}

func TestTopeDeDiferencias(t *testing.T) {
	var a, b strings.Builder
	a.WriteString("[")
	b.WriteString("[")
	for i := 0; i < 30; i++ {
		if i > 0 {
			a.WriteString(",")
			b.WriteString(",")
		}
		a.WriteString("1")
		b.WriteString("2")
	}
	a.WriteString("]")
	b.WriteString("]")
	r := Comparar(lado(200, "application/json", a.String()), lado(200, "application/json", b.String()), Opciones{MaxDiferencias: 10})
	if len(r.Diferencias) != 10 || r.Omitidas != 20 {
		t.Fatalf("listadas %d, omitidas %d", len(r.Diferencias), r.Omitidas)
	}
	if !strings.Contains(r.Resumen, "30 puntos") {
		t.Fatalf("el resumen cuenta todas: %q", r.Resumen)
	}
}

func TestEstadoYCabeceras(t *testing.T) {
	base, rama := lado(200, "application/json", `{"a":1}`), lado(500, "application/json", `{"a":1}`)
	rama.Cabeceras.Set("Location", "/login")
	base.Cabeceras.Set("Date", "ayer") // no se compara
	rama.Cabeceras.Set("Date", "hoy")
	r := Comparar(base, rama, Opciones{})
	if r.Igual || r.EstadoIgual || !r.CuerpoIgual {
		t.Fatalf("%+v", r)
	}
	if len(r.Cabeceras) != 1 || r.Cabeceras[0].Nombre != "Location" || r.Cabeceras[0].Rama != "/login" {
		t.Fatalf("cabeceras: %+v", r.Cabeceras)
	}
	if !strings.Contains(r.Resumen, "estado 200 en la base, 500 en la rama") || !strings.Contains(r.Resumen, "Location") {
		t.Fatalf("resumen: %q", r.Resumen)
	}
}

func TestTipoDeContenidoDistinto(t *testing.T) {
	r := Comparar(lado(200, "application/json", `{"a":1}`), lado(200, "text/html", `<p>hola</p>`), Opciones{})
	if r.Igual || len(r.Cabeceras) != 1 || r.Cabeceras[0].Nombre != "Content-Type" {
		t.Fatalf("%+v", r)
	}
	if r.Cabeceras[0].Base != "application/json" || r.Cabeceras[0].Rama != "text/html" {
		t.Fatalf("el tipo se compara sin parámetros: %+v", r.Cabeceras)
	}
	// Uno es JSON y el otro no: se compara como texto y se avisa.
	if r.Formato != FormatoTexto || len(r.Avisos) == 0 {
		t.Fatalf("formato %q avisos %v", r.Formato, r.Avisos)
	}
}

func TestJSONInvalidoCaeATexto(t *testing.T) {
	r := Comparar(lado(200, "application/json", "{\n \"a\": 1\n}"), lado(200, "application/json", "{\n \"a\": 2,\n}"), Opciones{})
	if r.Formato != FormatoTexto || r.CuerpoIgual || len(r.Trozos) == 0 {
		t.Fatalf("%+v", r)
	}
	if len(r.Avisos) == 0 {
		t.Fatal("falta el aviso de JSON inválido")
	}
	// Texto detrás del valor tampoco es JSON.
	if _, _, ok := diffJSON(`{"a":1} basura`, `{"a":1}`, Opciones{}); ok {
		t.Fatal("texto sobrante: no es JSON")
	}
}

func TestDetectaJSONSinTipo(t *testing.T) {
	r := Comparar(lado(200, "", `{"a":1}`), lado(200, "text/plain", `{"a":2}`), Opciones{})
	if r.Formato != FormatoJSON || len(r.Diferencias) != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestHTMLPorLineasConContexto(t *testing.T) {
	base := lado(200, "text/html; charset=utf-8", `<html><body><h1>Tienda</h1><ul><li>taza</li><li>plato</li></ul><footer>2026</footer></body></html>`)
	rama := lado(200, "text/html", `<html><body><h1>Tienda</h1><ul><li>taza</li><li>plato</li><li>vaso</li></ul><footer>2026</footer></body></html>`)
	r := Comparar(base, rama, Opciones{})
	if r.Igual || r.Formato != FormatoHTML || len(r.Trozos) != 1 {
		t.Fatalf("%+v", r)
	}
	var mas, menos, ctx int
	for _, l := range r.Trozos[0].Lineas {
		switch l.Op {
		case "+":
			mas++
			if l.Texto != "<li>vaso</li>" {
				t.Errorf("línea añadida: %q", l.Texto)
			}
		case "-":
			menos++
		default:
			ctx++
		}
	}
	if mas != 1 || menos != 0 || ctx != 6 {
		t.Fatalf("+%d -%d contexto %d: %+v", mas, menos, ctx, r.Trozos[0])
	}
	if r.Trozos[0].DesdeBase != 4 || r.Trozos[0].DesdeRama != 4 {
		t.Fatalf("posición del trozo: %+v", r.Trozos[0])
	}
}

func TestHTMLIgnoraEspaciosYSaltos(t *testing.T) {
	a := lado(200, "text/html", "<div>\n   <p>hola   mundo</p>\n\n</div>")
	b := lado(200, "text/html", "<div><p>hola mundo</p></div>")
	if r := Comparar(a, b, Opciones{}); !r.Igual {
		t.Fatalf("solo cambia el espacio en blanco: %+v", r)
	}
}

func TestTextoCambiosSeparadosHacenDosTrozos(t *testing.T) {
	var a, b []string
	for i := 1; i <= 40; i++ {
		l := "linea " + string(rune('A'+i%26)) + strings.Repeat("x", i)
		a, b = append(a, l), append(b, l)
	}
	b[2] = "cambiada arriba"
	b[35] = "cambiada abajo"
	r := Comparar(lado(200, "text/plain", strings.Join(a, "\n")+"\n"), lado(200, "text/plain", strings.Join(b, "\n")+"\n"), Opciones{})
	if r.Formato != FormatoTexto || len(r.Trozos) != 2 {
		t.Fatalf("trozos: %d %+v", len(r.Trozos), r.Trozos)
	}
	if !strings.Contains(r.Resumen, "2 líneas quitadas, 2 añadidas") {
		t.Fatalf("resumen: %q", r.Resumen)
	}
}

func TestTextoCambiosCercanosComparteTrozo(t *testing.T) {
	r := Comparar(lado(200, "text/plain", "a\nb\nc\nd\ne\nf\ng"), lado(200, "text/plain", "a\nB\nc\nd\ne\nF\ng"), Opciones{})
	if len(r.Trozos) != 1 {
		t.Fatalf("dos cambios a 3 líneas de distancia van juntos: %+v", r.Trozos)
	}
}

func TestTextoTopeDeLineas(t *testing.T) {
	var a, b strings.Builder
	for i := 0; i < 1000; i++ {
		a.WriteString("base\n")
		b.WriteString("rama\n")
	}
	r := Comparar(lado(200, "text/plain", a.String()), lado(200, "text/plain", b.String()), Opciones{})
	total := 0
	for _, tr := range r.Trozos {
		total += len(tr.Lineas)
	}
	if total != maxLineasDiff || r.Omitidas != 2000-maxLineasDiff {
		t.Fatalf("devueltas %d, omitidas %d", total, r.Omitidas)
	}
}

func TestTextoDemasiadoDistintoNoReviente(t *testing.T) {
	var a, b strings.Builder
	for i := 0; i < 3000; i++ {
		a.WriteString("a" + strings.Repeat("1", i%7) + "\n")
		b.WriteString("b" + strings.Repeat("2", i%5) + "\n")
	}
	r := Comparar(lado(200, "text/plain", a.String()), lado(200, "text/plain", b.String()), Opciones{})
	if r.Igual || r.CuerpoIgual || len(r.Trozos) != 0 {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(r.Resumen, "demasiado distinto") {
		t.Fatalf("resumen: %q", r.Resumen)
	}
}

func TestVacioYBinario(t *testing.T) {
	if r := Comparar(lado(204, "", ""), lado(204, "", ""), Opciones{}); !r.Igual || r.Formato != FormatoVacio {
		t.Fatalf("%+v", r)
	}
	a := Lado{Estado: 200, Binario: true, CuerpoTam: 4}
	b := Lado{Estado: 200, Binario: true, CuerpoTam: 5}
	r := Comparar(a, b, Opciones{})
	if r.Igual || r.Formato != FormatoBinario || !strings.Contains(r.Resumen, "binario") {
		t.Fatalf("%+v", r)
	}
	if r := Comparar(a, a, Opciones{}); !r.Igual || len(r.Avisos) == 0 {
		t.Fatalf("mismo tamaño: igual con aviso: %+v", r)
	}
}

func TestTruncadoSeAvisa(t *testing.T) {
	a := lado(200, "text/plain", "uno\ndos")
	a.Truncado = true
	r := Comparar(a, lado(200, "text/plain", "uno\ndos"), Opciones{})
	if !r.Igual || !r.Truncado || len(r.Avisos) == 0 || !strings.Contains(r.Resumen, "cortó") {
		t.Fatalf("%+v", r)
	}
}

func TestValoresLargosSeRecortan(t *testing.T) {
	largo := strings.Repeat("ñ", 500)
	r := Comparar(lado(200, "application/json", `{"a":"`+largo+`"}`), lado(200, "application/json", `{"a":"otro"}`), Opciones{})
	if len(r.Diferencias) != 1 {
		t.Fatal(r.Diferencias)
	}
	if got := []rune(r.Diferencias[0].Base); len(got) != maxValor+1 || got[len(got)-1] != '…' {
		t.Fatalf("recortado a %d runas", len(got))
	}
}
