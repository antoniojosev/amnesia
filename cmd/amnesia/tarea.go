package main

import (
	"encoding/xml"
	"strings"
)

// nombreTarea es el nombre de la tarea de inicio de sesión de Windows.
const nombreTarea = "amnesia"

// generarTarea produce la definición XML (Programador de tareas de Windows) de la
// tarea que arranca el daemon al iniciar sesión: sin límite de duración y con
// reintento si el daemon cae. usuario (DOMINIO\nombre) ata la tarea y su disparador
// a quien la registra: sin él, un disparador «al iniciar sesión cualquiera» exige
// ser administrador para registrarla. Se lanza con `cmd /S /C` (para poder fijar
// AMNESIA_HOME cuando el home no es el estándar) dentro de `conhost.exe --headless`,
// que le quita la ventana de consola: una consola visible se podría cerrar y con
// ella caería el daemon. Es texto puro: se puede generar (y probar) en cualquier sistema.
func generarTarea(binario, home, homeDefecto, usuario string) string {
	var cmd strings.Builder
	cmd.WriteString(`--headless cmd.exe /S /C "`)
	if home != homeDefecto {
		cmd.WriteString(`set "AMNESIA_HOME=` + home + `" && `)
	}
	cmd.WriteString(`"` + binario + `" serve"`)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-16"?>` + "\n")
	b.WriteString(`<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">` + "\n")
	b.WriteString("  <RegistrationInfo><Description>amnesia: daemon de tarjetas y workspaces</Description></RegistrationInfo>\n")
	userID := ""
	if usuario != "" {
		userID = "<UserId>" + escaparXML(usuario) + "</UserId>"
	}
	b.WriteString("  <Triggers><LogonTrigger><Enabled>true</Enabled>" + userID + "</LogonTrigger></Triggers>\n")
	b.WriteString("  <Principals><Principal id=\"Author\">" + userID + "<LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>\n")
	b.WriteString("  <Settings>\n")
	b.WriteString("    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>\n")
	b.WriteString("    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>\n")
	b.WriteString("    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>\n")
	b.WriteString("    <StartWhenAvailable>true</StartWhenAvailable>\n")
	b.WriteString("    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>\n")
	b.WriteString("    <RestartOnFailure><Interval>PT1M</Interval><Count>3</Count></RestartOnFailure>\n")
	b.WriteString("  </Settings>\n")
	b.WriteString("  <Actions Context=\"Author\"><Exec><Command>conhost.exe</Command><Arguments>")
	_ = xml.EscapeText(&b, []byte(cmd.String()))
	b.WriteString("</Arguments></Exec></Actions>\n")
	b.WriteString("</Task>\n")
	return b.String()
}

func escaparXML(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
