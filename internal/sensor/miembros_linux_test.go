//go:build linux

package sensor

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestMiembrosDelGrupoEncuentraALosDeSuGrupoYSoloEsos(t *testing.T) {
	// Un hijo en el mismo grupo que la prueba y otro en un grupo propio.
	mismo := exec.Command("sleep", "30")
	if err := mismo.Start(); err != nil {
		t.Skip("sin sleep:", err)
	}
	defer func() { _ = mismo.Process.Kill(); _ = mismo.Wait() }()
	aparte := exec.Command("sleep", "30")
	aparte.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := aparte.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = aparte.Process.Kill(); _ = aparte.Wait() }()

	vistos := map[int]string{}
	for _, m := range MiembrosDelGrupo(syscall.Getpgrp()) {
		vistos[m.PID] = m.Nombre
	}
	if vistos[os.Getpid()] == "" || vistos[mismo.Process.Pid] != "sleep" {
		t.Fatalf("faltan miembros del grupo: %v", vistos)
	}
	if _, ok := vistos[aparte.Process.Pid]; ok {
		t.Fatalf("un proceso de otro grupo salió como miembro: %v", vistos)
	}
	if MiembrosDelGrupo(0) != nil || MiembrosDelGrupo(-3) != nil {
		t.Fatal("un grupo inválido no tiene miembros")
	}
}
