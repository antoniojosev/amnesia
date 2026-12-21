package sensor

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestElegirPrimerPlano(t *testing.T) {
	// Sin hijos: la shell.
	if pid, n := elegirPrimerPlano(10, "pwsh.exe", nil); pid != 10 || n != "pwsh.exe" {
		t.Fatalf("sin hijos: %d %s", pid, n)
	}
	hijos := []hijoProc{
		{pid: 11, nombre: "conhost.exe", inicio: 900},
		{pid: 12, nombre: "make.exe", inicio: 100},
		{pid: 13, nombre: "node.exe", inicio: 200},
		{pid: 14, nombre: "OpenConsole.exe", inicio: 999},
	}
	// El último que arrancó, sin contar los de la consola.
	if pid, n := elegirPrimerPlano(10, "pwsh.exe", hijos); pid != 13 || n != "node.exe" {
		t.Fatalf("con hijos: %d %s", pid, n)
	}
	// Solo hijos de consola: sigue mandando la shell.
	if pid, _ := elegirPrimerPlano(10, "cmd.exe", hijos[:1]); pid != 10 {
		t.Fatalf("solo consola: %d", pid)
	}
}

// Tras salir el agente, el envoltorio deja `cmd /C "agente & pwsh"`: la pwsh es hija
// de cmd (que sigue siendo la base) y los comandos de la persona son nietos.
func TestPrimerPlanoAtraviesaShellsAnidadas(t *testing.T) {
	arbol := map[int][]hijoProc{
		10: {{pid: 11, nombre: "conhost.exe", inicio: 1}, {pid: 20, nombre: "pwsh.exe", inicio: 5}},
		20: {{pid: 21, nombre: "conhost.exe", inicio: 6}},
	}
	leer := func(pid int) []hijoProc { return arbol[pid] }
	// pwsh sin comandos: la persona está en su shell, que cuenta como la base.
	if pid, n := primerPlanoDesde(10, "cmd.exe", leer); pid != 10 || n != "cmd.exe" {
		t.Fatalf("pwsh ociosa: %d %s", pid, n)
	}
	// La persona lanza ping en la pwsh: el nieto es el comando en primer plano.
	arbol[20] = append(arbol[20], hijoProc{pid: 30, nombre: "PING.EXE", inicio: 9})
	if pid, n := primerPlanoDesde(10, "cmd.exe", leer); pid != 30 || n != "PING.EXE" {
		t.Fatalf("cmd→pwsh→ping: %d %s", pid, n)
	}
	// Mientras corre el agente (no es una shell) el primer plano es el agente.
	arbol[10] = []hijoProc{{pid: 40, nombre: "claude.exe", inicio: 2}}
	if pid, n := primerPlanoDesde(10, "cmd.exe", leer); pid != 40 || n != "claude.exe" {
		t.Fatalf("agente: %d %s", pid, n)
	}
	// Un bucle de shells no se persigue sin fin.
	bucle := func(pid int) []hijoProc { return []hijoProc{{pid: pid + 1, nombre: "cmd.exe", inicio: 1}} }
	if pid, _ := primerPlanoDesde(10, "cmd.exe", bucle); pid != 10 {
		t.Fatalf("bucle: %d", pid)
	}
}

func TestEsShell(t *testing.T) {
	for _, n := range []string{"cmd.exe", "CMD.EXE", "pwsh.exe", "powershell.exe", "bash", "bash.exe"} {
		if !esShell(n) {
			t.Errorf("%s es una shell", n)
		}
	}
	for _, n := range []string{"claude.exe", "ping.exe", "node.exe", ""} {
		if esShell(n) {
			t.Errorf("%s no es una shell", n)
		}
	}
}

// El proceso de prueba hace de shell: un hijo suyo es el comando en primer plano.
func TestPrimerPlanoPorArbolConProcesoReal(t *testing.T) {
	if pid, _, ok := PrimerPlanoPorArbol(os.Getpid()); !ok || pid != os.Getpid() {
		t.Fatalf("sin hijos debe ser la propia shell: pid %d ok %v", pid, ok)
	}
	// os.Executable da la ruta completa: con os.Args[0] relativo (un .test.exe
	// ejecutado por nombre) Go se niega a lanzarlo (exec.ErrDot).
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestAyudanteDormir$")
	cmd.Env = append(os.Environ(), "AMNESIA_HELPER_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	fin := time.Now().Add(5 * time.Second)
	for {
		pid, nombre, ok := PrimerPlanoPorArbol(os.Getpid())
		if ok && pid == cmd.Process.Pid && nombre != "" {
			return
		}
		if time.Now().After(fin) {
			t.Fatalf("no vio al hijo %d: pid %d nombre %q ok %v", cmd.Process.Pid, pid, nombre, ok)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPrimerPlanoPorArbolPidInvalido(t *testing.T) {
	if _, _, ok := PrimerPlanoPorArbol(0); ok {
		t.Fatal("pid 0 no es una shell")
	}
	if _, _, ok := PrimerPlanoPorArbol(1 << 30); ok {
		t.Fatal("un pid que no existe no es una shell")
	}
}

// TestAyudanteDormir no es una prueba: es el proceso hijo de la anterior.
func TestAyudanteDormir(t *testing.T) {
	if os.Getenv("AMNESIA_HELPER_SLEEP") == "" {
		t.Skip("solo como proceso auxiliar")
	}
	time.Sleep(time.Minute)
}
