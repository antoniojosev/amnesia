package main

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

type tareaXML struct {
	Trigger []struct {
		Usuario string `xml:"UserId"`
	} `xml:"Triggers>LogonTrigger"`
	UsuarioPr string `xml:"Principals>Principal>UserId"`
	Comando   string `xml:"Actions>Exec>Command"`
	Argumento string `xml:"Actions>Exec>Arguments"`
	Reinicio  string `xml:"Settings>RestartOnFailure>Count"`
	Limite    string `xml:"Settings>ExecutionTimeLimit"`
}

func leerTarea(t *testing.T, def string) tareaXML {
	t.Helper()
	var x tareaXML
	d := xml.NewDecoder(strings.NewReader(def))
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) {
		return in, nil // el texto de la prueba es UTF-8 aunque declare UTF-16
	}
	if err := d.Decode(&x); err != nil {
		t.Fatalf("XML inválido: %v\n%s", err, def)
	}
	return x
}

func TestGenerarTarea(t *testing.T) {
	x := leerTarea(t, generarTarea(`C:\Users\ana\AppData\Local\amnesia\amnesia.exe`, `C:\amnesia`, `C:\amnesia`, `PC-ANA\ana`))
	if len(x.Trigger) != 1 {
		t.Errorf("debe dispararse al iniciar sesión: %+v", x)
	}
	if x.Trigger[0].Usuario != `PC-ANA\ana` || x.UsuarioPr != `PC-ANA\ana` {
		t.Errorf("la tarea y su disparador deben ser del usuario que la registra: %q %q", x.Trigger[0].Usuario, x.UsuarioPr)
	}
	// Sin ventana de consola: cmd corre dentro de conhost --headless.
	if x.Comando != "conhost.exe" || x.Argumento != `--headless cmd.exe /S /C ""C:\Users\ana\AppData\Local\amnesia\amnesia.exe" serve"` {
		t.Errorf("acción: %q %q", x.Comando, x.Argumento)
	}
	if x.Limite != "PT0S" || x.Reinicio != "3" {
		t.Errorf("sin límite de duración y con reintento: %+v", x)
	}
}

func TestGenerarTareaFijaElHomeSiNoEsElEstandar(t *testing.T) {
	x := leerTarea(t, generarTarea(`C:\a b\amnesia.exe`, `D:\datos & más\amnesia`, `C:\amnesia`, ""))
	if !strings.Contains(x.Argumento, `set "AMNESIA_HOME=D:\datos & más\amnesia" && "C:\a b\amnesia.exe" serve`) {
		t.Errorf("falta AMNESIA_HOME: %q", x.Argumento)
	}
	// Con el home estándar no se fija nada.
	if strings.Contains(leerTarea(t, generarTarea("a.exe", `C:\x`, `C:\x`, "")).Argumento, "AMNESIA_HOME") {
		t.Error("no debe fijar AMNESIA_HOME con el home estándar")
	}
}

// El & del home va escapado en el XML (&amp;), no como XML roto.
func TestGenerarTareaEscapaElXML(t *testing.T) {
	def := generarTarea("a.exe", `D:\a&b`, `C:\x`, "")
	if !strings.Contains(def, "a&amp;b") || strings.Contains(def, "a&b") {
		t.Errorf("sin escapar:\n%s", def)
	}
}

// Sin usuario (no se pudo leer) no se escribe un <UserId> vacío.
func TestGenerarTareaSinUsuarioNoPoneUserId(t *testing.T) {
	if strings.Contains(generarTarea("a.exe", `C:\x`, `C:\x`, ""), "UserId") {
		t.Error("UserId vacío")
	}
}
