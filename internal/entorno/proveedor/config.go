package proveedor

import (
	"time"

	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// DesdeOrigen construye el proveedor de un origen configurado como comando.
// Devuelve nil si el origen no es un comando (es la implementación propia o un
// preset de primera mano): quien llama usa entonces lo suyo. dir es el
// directorio desde el que se resuelven los programas con ruta relativa (la
// raíz del workspace) y env el entorno base del proceso (nil = el mínimo).
func DesdeOrigen(o integraciones.Origen, dir string, env []string) *Proveedor {
	if len(o.Comando) == 0 {
		return nil
	}
	return &Proveedor{
		Comando: append([]string(nil), o.Comando...),
		Dir:     dir,
		Timeout: time.Duration(o.TimeoutS) * time.Second,
		Entorno: env,
	}
}

// SecretosDe arma el adaptador de Secretos con los comandos que la
// configuración declare; las operaciones sin comando quedan como no
// soportadas por este adaptador.
func SecretosDe(c integraciones.Secretos, dir string, env []string, ctx Contexto) *Secretos {
	return &Secretos{
		CargarCon:    DesdeOrigen(c.Cargar, dir, env),
		CompartirCon: DesdeOrigen(c.Compartir, dir, env),
		TraerCon:     DesdeOrigen(c.Traer, dir, env),
		Contexto:     ctx,
	}
}

// ErroresDe arma el adaptador de Errores si la configuración declara un
// comando; si no, devuelve nil.
func ErroresDe(o integraciones.Origen, dir string, env []string, ctx Contexto) *Errores {
	p := DesdeOrigen(o, dir, env)
	if p == nil {
		return nil
	}
	return &Errores{Proveedor: *p, Contexto: ctx}
}
