package proveedor

import (
	"context"
	"fmt"
	"strings"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

// Errores implementa contratos.Errores sobre un proveedor por comando.
type Errores struct {
	Proveedor Proveedor
	// Contexto aporta lo que no depende del entorno concreto (AMNESIA_URL por
	// defecto…); Proyecto completa workspace, tarjeta y entorno con los del entorno dado.
	Contexto Contexto
}

var _ contratos.Errores = (*Errores)(nil)

func (e *Errores) contexto(en domain.Entorno) Contexto {
	c := e.Contexto
	if en.Workspace != "" {
		c.Workspace = en.Workspace
	}
	if en.Slug != "" {
		c.Entorno = en.Slug
	}
	if en.App != nil && en.App.URL != "" {
		c.URL = en.App.URL
	} else if en.URL != "" {
		c.URL = en.URL
	}
	return c
}

// Proyecto invoca «proyecto» con {entorno, nombre}: el slug del entorno y el
// nombre con que crear el proyecto en la herramienta. Espera {id, dsn, panel}.
func (e *Errores) Proyecto(ctx context.Context, en domain.Entorno) (contratos.ProyectoErrores, error) {
	nombre := en.Slug
	if en.Repo != "" && en.Slug != "" {
		nombre = en.Repo + " " + en.Slug
	}
	var out contratos.ProyectoErrores
	err := e.Proveedor.InvocarJSON(ctx, "proyecto", e.contexto(en), map[string]string{"entorno": en.Slug, "nombre": nombre}, &out)
	if err != nil {
		return contratos.ProyectoErrores{}, traducir(err)
	}
	if strings.TrimSpace(out.ID) == "" {
		return contratos.ProyectoErrores{}, fmt.Errorf("proveedor %s proyecto: la salida no trae «id»", e.Proveedor.Programa())
	}
	return out, nil
}

// Resumen invoca «resumen» con {id} y espera {sin_resolver, ultimos:[…]}.
func (e *Errores) Resumen(ctx context.Context, id string) (contratos.ResumenErrores, error) {
	var out contratos.ResumenErrores
	if err := e.Proveedor.InvocarJSON(ctx, "resumen", e.Contexto, map[string]string{"id": id}, &out); err != nil {
		return contratos.ResumenErrores{}, traducir(err)
	}
	return out, nil
}

// Borrar invoca «borrar» con {id}; la salida (normalmente «{}») se ignora.
func (e *Errores) Borrar(ctx context.Context, id string) error {
	return traducir(e.Proveedor.InvocarJSON(ctx, "borrar", e.Contexto, map[string]string{"id": id}, nil))
}
