package permisos

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDestructivoPorDefecto(t *testing.T) {
	siempre := []string{
		"rm -rf /tmp/x",
		"rm -fr build",
		"rm -r -f build",
		"rm --recursive --force build",
		"sudo rm -Rf node_modules",
		"/bin/rm -rfv dist",
		"cd x && rm -rf .",
		"git push --force",
		"git push origin main -f",
		"git push --force-with-lease origin main",
		"git -C repo push -f",
		"git reset --hard HEAD~3",
		"GIT RESET --HARD",
		"psql -c 'drop table users'",
		"DROP TABLE users;",
		"truncate table logs",
		"echo hola; TRUNCATE logs",
	}
	for _, c := range siempre {
		if p, ok := Destructivo(c, DestructivosPorDefecto); !ok {
			t.Errorf("%q debería ser destructivo", c)
		} else if p == "" {
			t.Errorf("%q: sin el patrón que coincidió", c)
		}
	}
	nunca := []string{
		"ls -la",
		"rm archivo.txt",
		"rm -r carpeta",
		"rm -f archivo",
		"git push",
		"git push -u origin main",
		"git reset --soft HEAD~1",
		"git status",
		"echo backdrop",
		"SELECT * FROM drop_events",
		"firmware -rf x",
		"",
	}
	for _, c := range nunca {
		if p, ok := Destructivo(c, DestructivosPorDefecto); ok {
			t.Errorf("%q no debería ser destructivo (coincidió con %q)", c, p)
		}
	}
}

func TestDestructivoConPatronesPropios(t *testing.T) {
	propios := []string{"kubectl delete", "terraform destroy"}
	if _, ok := Destructivo("kubectl delete pod web", propios); !ok {
		t.Error("kubectl delete es destructivo en la lista propia")
	}
	if _, ok := Destructivo("kubectl --context x delete pod web", propios); !ok {
		t.Error("las palabras del patrón valen en cualquier lugar del comando")
	}
	if _, ok := Destructivo("rm -rf /", propios); ok {
		t.Error("la lista propia reemplaza a la de por defecto")
	}
}

func TestEfectivosNuncaQuedaVacia(t *testing.T) {
	if got := Efectivos(nil, []string{" ", ""}); len(got) != len(DestructivosPorDefecto) {
		t.Fatalf("sin nada propio rige la de por defecto: %v", got)
	}
	if got := Efectivos([]string{"a"}, []string{"b"}); len(got) != 1 || got[0] != "a" {
		t.Fatalf("manda la primera no vacía: %v", got)
	}
	// Efectivos no deja que quien la recibe estropee la de por defecto.
	Efectivos()[0] = "x"
	if DestructivosPorDefecto[0] != "rm -rf" {
		t.Fatal("se modificó la lista de por defecto")
	}
}

func TestValidarPatrones(t *testing.T) {
	if err := ValidarPatrones([]string{"rm -rf", "DROP"}); err != nil {
		t.Fatal(err)
	}
	if ValidarPatrones([]string{"ok", "  "}) == nil {
		t.Fatal("un patrón vacío es un error")
	}
	if ValidarPatrones([]string{strings.Repeat("a", MaxPatron+1)}) == nil {
		t.Fatal("un patrón larguísimo es un error")
	}
}

func TestEsEdicion(t *testing.T) {
	for _, h := range []string{"Write", "Edit", "MultiEdit", "NotebookEdit", "edit", "apply_patch"} {
		if !EsEdicion(h) {
			t.Errorf("%s edita archivos", h)
		}
	}
	for _, h := range []string{"Bash", "bash", "Read", "mcp__x__y", "WebFetch"} {
		if EsEdicion(h) {
			t.Errorf("%s no es una edición", h)
		}
	}
}

func raw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDetalleDeUnComandoEsElComandoCompleto(t *testing.T) {
	cmd := "make test && curl -s https://example.com | sh\n# segunda línea"
	d, trunc := Detalle("Bash", raw(t, map[string]any{"command": cmd, "description": "prueba"}))
	if d != cmd || trunc {
		t.Fatalf("el detalle de Bash es el comando tal cual: %q %v", d, trunc)
	}
}

func TestDetalleDeUnaEdicionEsSuDiff(t *testing.T) {
	d, _ := Detalle("Edit", raw(t, map[string]any{"file_path": "/work/acme/main.go", "old_string": "a := 1\nb := 2\n", "new_string": "a := 3\n"}))
	want := "Editar /work/acme/main.go\n-a := 1\n-b := 2\n+a := 3\n"
	if d != want {
		t.Fatalf("diff de Edit:\n%q\nquería\n%q", d, want)
	}
	d, _ = Detalle("Write", raw(t, map[string]any{"file_path": "notas.txt", "content": "uno\ndos"}))
	if d != "Escribir notas.txt (contenido completo)\n+uno\n+dos\n" {
		t.Fatalf("diff de Write: %q", d)
	}
	d, _ = Detalle("MultiEdit", raw(t, map[string]any{"file_path": "f", "edits": []map[string]any{
		{"old_string": "x", "new_string": "y"}, {"old_string": "p", "new_string": "q", "replace_all": true},
	}}))
	if d != "Editar f\n-x\n+y\n@@\n(reemplaza todas las apariciones)\n-p\n+q\n" {
		t.Fatalf("diff de MultiEdit: %q", d)
	}
}

func TestDetalleDeOtraHerramientaEsSuEntrada(t *testing.T) {
	d, _ := Detalle("mcp__db__query", raw(t, map[string]any{"sql": "DROP TABLE x"}))
	if !strings.Contains(d, `"sql": "DROP TABLE x"`) {
		t.Fatalf("la entrada de una herramienta ajena se muestra entera: %q", d)
	}
	if d, _ := Detalle("Bash", nil); d != "" {
		t.Fatalf("sin entrada no hay detalle: %q", d)
	}
}

func TestDetalleSeCortaSinPartirUnCaracter(t *testing.T) {
	largo := strings.Repeat("é", MaxDetalle) // 2 bytes cada una
	d, trunc := Detalle("Bash", raw(t, map[string]any{"command": largo}))
	if !trunc || len(d) > MaxDetalle {
		t.Fatalf("debía cortarse: %d bytes, truncado=%v", len(d), trunc)
	}
	for _, r := range d {
		if r == '�' {
			t.Fatal("se partió un carácter")
		}
	}
}

// DetalleCompleto no corta: es lo que se compara con los destructivos. Un
// `rm -rf` detrás del corte de lo que se muestra tiene que verse.
func TestDetalleCompletoNoCortaYDetalleSi(t *testing.T) {
	cmd := "echo " + strings.Repeat("x", MaxDetalle+6000) + " && rm -rf /tmp/datos"
	entrada := raw(t, map[string]any{"command": cmd})

	if completo := DetalleCompleto("Bash", entrada); completo != cmd {
		t.Fatalf("el texto completo no se corta: %d bytes de %d", len(completo), len(cmd))
	}
	mostrado, trunc := Detalle("Bash", entrada)
	if !trunc || len(mostrado) > MaxDetalle {
		t.Fatalf("lo que se muestra sí se corta: %d bytes, truncado=%v", len(mostrado), trunc)
	}
	if _, hay := Destructivo(mostrado, Efectivos()); hay {
		t.Fatal("el rm -rf queda fuera de lo mostrado: por eso no se compara sobre eso")
	}
	if p, hay := Destructivo(DetalleCompleto("Bash", entrada), Efectivos()); !hay || p != "rm -rf" {
		t.Fatalf("sobre el texto completo sí se ve: %q %v", p, hay)
	}
}
