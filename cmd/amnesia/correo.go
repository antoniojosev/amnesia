package main

import (
	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// montarCorreo arma el atrapa-correos de los entornos (E3.5): un contenedor de
// Mailpit por tarjeta, por Docker. Es opcional: sin Docker el entorno arranca
// igual y la API dice por qué no hay atrapa-correos; con Docker, solo arranca
// con el entorno si integraciones.correo.activo lo pide (o por entorno, con
// POST …/entorno/correo).
//
// Se retira cuando el entorno se apaga (down o destroy: se suma a lo que ya
// hacía AlApagar) y cuando el barrido de limpieza ve que su tarjeta desapareció.
// La activación a mano sobrevive a down y la suelta destroy (AlDestruir, que
// serve.go arma después y llama a CorreoEntorno.Olvidar).
func montarCorreo(tr *app.Trabajo, integ *integraciones.Servicio) *app.CorreoEntorno {
	c := &app.CorreoEntorno{Trabajo: tr, Docker: &docker.CLI{}, Config: integ.Config}
	if tr.Entornos != nil {
		tr.Entornos.Correo = c
		previo := tr.Entornos.AlApagar
		tr.Entornos.AlApagar = func(tablero, tarjeta string) {
			if previo != nil {
				previo(tablero, tarjeta)
			}
			c.Apagar(tablero, tarjeta)
		}
	}
	tr.CorreoDe = c.CorreoDe
	return c
}
