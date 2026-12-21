package domain

import (
	"encoding/json"
	"fmt"
	"reflect"
	"time"
)

// Aplicar proyecta un evento ya validado sobre la tarjeta. Para tarjeta.creada,
// t debe ser una tarjeta vacía con ID fijado. Los eventos de tablero no pasan por aquí.
// Regla de fusión: escalares = último evento gana (el orden lo da Seq);
// bitácora, decisiones, problemas, anotaciones, sesiones = unión en orden de llegada.
func Aplicar(tab Tablero, t *Tarjeta, ev Evento) error {
	switch ev.Tipo {
	case EvTarjetaCreada:
		var p PayloadTarjetaCreada
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		t.Tablero = ev.Tablero
		t.Titulo = p.Titulo
		t.Estado = p.Estado
		if t.Estado == "" {
			t.Estado = tab.ColumnaInicial()
		}
		t.Responsable, t.Prioridad, t.Etiquetas, t.Origen = p.Responsable, p.Prioridad, p.Etiquetas, p.Origen
		t.Padre = p.Padre
		t.Tipo = p.Tipo
		if t.Tipo == "" {
			t.Tipo = TipoTrabajo
		}
		t.Creada, t.EstadoDesde = ev.Ts, ev.Ts
		if p.Spec != nil {
			agregarSpec(t, *p.Spec, ev)
		}

	case EvTarjetaCampo:
		var p PayloadCampo
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		if err := aplicarCampo(t, p); err != nil {
			return err
		}

	case EvTarjetaPadre:
		var p PayloadPadre
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		t.Padre = p.Padre

	case EvTarjetaGrupo:
		var p PayloadGrupo
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		if p.ID == "" {
			t.Grupo = nil
		} else {
			t.Grupo = &Grupo{ID: p.ID, Titulo: p.Titulo}
		}

	case EvEstadoCambiado:
		var p PayloadEstado
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		t.Estado, t.EstadoDesde = p.A, ev.Ts

	case EvMarcaBloqueada:
		var p PayloadBloqueada
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		t.Bloqueada, t.EsperaA = p.Valor, p.EsperaA
		if !p.Valor {
			t.EsperaA = nil
		}

	case EvSpecActualizada:
		var p SpecEntrada
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		agregarSpec(t, p, ev)

	case EvSpecMotivo:
		var p PayloadMotivo
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		t.Spec[p.Version-1].Motivo = p.Motivo

	case EvCasillaMarcada:
		var p PayloadCasilla
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		t.Spec[len(t.Spec)-1].HechoCuando[p.Indice].Marcada = p.Valor

	case EvBitacora, EvProblema:
		var p PayloadTexto
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		e := Entrada{Ts: ev.Ts, Autor: ev.Autor, Texto: p.Texto}
		if ev.Tipo == EvBitacora {
			t.Bitacora = append(t.Bitacora, e)
		} else {
			t.Problemas = append(t.Problemas, e)
		}

	case EvDecision:
		var p PayloadDecision
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		t.Decisiones = append(t.Decisiones, Decision{Ts: ev.Ts, Autor: ev.Autor, Que: p.Que, PorQue: p.PorQue, Alternativas: p.Alternativas})

	case EvAnotacion:
		t.Anotaciones = append(t.Anotaciones, RawAnot{Ts: ev.Ts, Autor: ev.Autor, Datos: ev.Payload})
	case EvRecorrido:
		t.Recorridos = append(t.Recorridos, RawAnot{Ts: ev.Ts, Autor: ev.Autor, Datos: ev.Payload})

	case EvSesionIniciada:
		var p PayloadSesion
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		// Retomar una sesión existente la reabre (misma conversación); no se duplica.
		reabierta := false
		for i := range t.Sesiones {
			if t.Sesiones[i].ID == p.SesionID {
				t.Sesiones[i].Fin, t.Sesiones[i].Resultado = time.Time{}, ""
				reabierta = true
			}
		}
		if !reabierta {
			t.SesionIDs = append(t.SesionIDs, p.SesionID)
			t.Sesiones = append(t.Sesiones, SesionTarjeta{Agente: p.Agente, ID: p.SesionID, Host: p.Host, Terminal: p.Terminal, Inicio: ev.Ts})
		}

	case EvSesionTerminada:
		var p PayloadSesion
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		for i := len(t.Sesiones) - 1; i >= 0; i-- {
			if t.Sesiones[i].ID == p.SesionID && t.Sesiones[i].Fin.IsZero() {
				t.Sesiones[i].Fin, t.Sesiones[i].Resultado = ev.Ts, p.Resultado
				break
			}
		}

	case EvCierreHecho:
		t.Cierre = CierreHecho
	case EvCierreFallido:
		t.Cierre = CierreFallido

	case EvEntornoCambiado:
		var p PayloadEntorno
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		t.Entorno = p.Entorno

	default:
		return fmt.Errorf("evento %s no aplica a tarjetas", ev.Tipo)
	}
	t.Actualizada = ev.Ts
	t.UltimoSeq = ev.Seq
	return nil
}

func agregarSpec(t *Tarjeta, p SpecEntrada, ev Evento) {
	casillas := ParsearCasillas(p.HechoCuando)
	if prev, ok := t.SpecVigente(); ok {
		casillas = ArrastrarMarcas(prev.HechoCuando, casillas)
	}
	if casillas == nil { // una spec sin «Hecho cuando» lleva [] y no null
		casillas = []Casilla{}
	}
	t.Spec = append(t.Spec, SpecVersion{
		Version: len(t.Spec) + 1, Que: p.Que, HechoCuando: casillas,
		Origen: p.Origen, Motivo: p.Motivo, Ts: ev.Ts, Autor: ev.Autor,
	})
}

func aplicarCampo(t *Tarjeta, p PayloadCampo) error {
	var dst any
	switch p.Campo {
	case "titulo":
		dst = &t.Titulo
	case "responsable":
		dst = &t.Responsable
	case "prioridad":
		dst = &t.Prioridad
	case "etiquetas":
		dst = &t.Etiquetas
	case "modelo":
		dst = &t.Modelo
	case "sin_contexto":
		dst = &t.SinContexto
	case "tipo":
		dst = &t.Tipo
	case "repos":
		dst = &t.Repos
	case "spec_refs":
		dst = &t.SpecRefs
	case "relacionadas":
		dst = &t.Relacionadas
	case "despliegue":
		dst = &t.Despliegue
	case "depende_de":
		dst = &t.DependeDe
	case "bloquea":
		dst = &t.Bloquea
	case "decisiones_dec":
		dst = &t.DecisionesDEC
	case "origen":
		dst = &t.Origen
	default:
		return fmt.Errorf("%w: %s", ErrCampoNoEditable, p.Campo)
	}
	// Se decodifica sobre un valor nuevo: Unmarshal sobre el actual reutiliza los
	// elementos de los slices y un subcampo omitido (p. ej. rama vacía) sobreviviría.
	v := reflect.ValueOf(dst).Elem()
	nuevo := reflect.New(v.Type())
	if err := json.Unmarshal(p.Valor, nuevo.Interface()); err != nil {
		return fmt.Errorf("campo %s: %w", p.Campo, err)
	}
	v.Set(nuevo.Elem())
	return nil
}
