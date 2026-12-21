package domain

import "testing"

func TestEsPersona(t *testing.T) {
	con := Tablero{Personas: []string{"ana", "luis"}}
	if !con.EsPersona("ana") || con.EsPersona("pepe") || con.EsPersona("") {
		t.Error("tablero con miembros: solo ellos")
	}
	sin := Tablero{Personas: []string{""}}
	if !sin.EsPersona("olgar") || sin.EsPersona("  ") {
		t.Error("tablero sin miembros con nombre: cualquiera con nombre")
	}
	if !(Tablero{}).EsPersona("ana") {
		t.Error("tablero sin personas: cualquiera con nombre")
	}
}
