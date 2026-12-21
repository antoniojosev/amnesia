//go:build windows

package ejecutar

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// No necesitan ConPTY: solo procesos y la API de procesos de Windows.

func TestExisteEnWindows(t *testing.T) {
	if !existe(os.Getpid()) {
		t.Fatal("el propio proceso existe")
	}
	if existe(1 << 30) {
		t.Fatal("un pid enorme no existe")
	}
	if grupoDe(os.Getpid()) != 0 {
		t.Fatal("Windows no tiene grupo de procesos que decir")
	}
}

func TestAislarYSenalarEnWindows(t *testing.T) {
	// os.Executable da la ruta completa: con os.Args[0] relativo (un .test.exe
	// ejecutado por nombre) Go se niega a lanzarlo (exec.ErrDot).
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(exe, "-test.run=^TestAyudanteDormirEjecutar$")
	c.Env = append(os.Environ(), "AMNESIA_HELPER_SLEEP=1")
	aislar(c)
	if c.SysProcAttr == nil || c.SysProcAttr.CreationFlags&syscall.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatal("aislar debe crear un grupo de procesos de consola nuevo")
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	hecho := make(chan struct{})
	go func() { _ = c.Wait(); close(hecho) }()
	senalarGrupo(c.Process.Pid, syscall.SIGTERM)
	select {
	case <-hecho:
	case <-time.After(10 * time.Second):
		senalar(c.Process.Pid, syscall.SIGKILL)
		t.Fatal("senalarGrupo no terminó el proceso")
	}
}

// TestAyudanteDormirEjecutar no es una prueba: es el proceso hijo de la anterior.
func TestAyudanteDormirEjecutar(t *testing.T) {
	if os.Getenv("AMNESIA_HELPER_SLEEP") == "" {
		t.Skip("solo como proceso auxiliar")
	}
	time.Sleep(time.Minute)
}
