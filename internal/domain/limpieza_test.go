package domain

import (
	"testing"
	"time"
)

func TestDecidirLimpieza(t *testing.T) {
	ahora := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	hace := func(d time.Duration) time.Time { return ahora.Add(-d) }
	const dia = 24 * time.Hour

	casos := []struct {
		nombre string
		e      EntradaLimpieza
		quiero AccionLimpieza
	}{
		// Apagado al pasar a hecho o descartada.
		{"hecho con el entorno listo", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoListo}}, LimpiezaApagar},
		{"descartada con el entorno arrancando", EntradaLimpieza{Rol: RolDescartada, Entorno: Entorno{Estado: EntornoArrancando}}, LimpiezaApagar},
		{"hecho con el entorno caído", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoCaido}}, LimpiezaApagar},
		{"en curso con el entorno listo no se toca", EntradaLimpieza{Rol: RolNinguno, Entorno: Entorno{Estado: EntornoListo}}, LimpiezaNada},
		{"revisión con el entorno listo no se toca", EntradaLimpieza{Rol: RolRevision, Entorno: Entorno{Estado: EntornoListo}}, LimpiezaNada},
		{"hecho con lo observado no es de amnesia", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoObservado}}, LimpiezaNada},
		{"hecho sin entorno", EntradaLimpieza{Rol: RolHecho}, LimpiezaNada},
		{"hecho con el entorno vacío", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoVacio}}, LimpiezaNada},

		// Destrucción a los N días (7 por defecto), contados desde lo último entre
		// apagarlo y llegar a la columna.
		{"apagado hace 8 días en hecho", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(8 * dia)}, EstadoDesde: hace(9 * dia)}, LimpiezaDestruir},
		{"apagado hace justo 7 días", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(7 * dia)}, EstadoDesde: hace(7 * dia)}, LimpiezaDestruir},
		{"apagado hace 6 días", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(6 * dia)}, EstadoDesde: hace(6 * dia)}, LimpiezaNada},
		{"apagado hace mucho pero la tarjeta acaba de terminarse", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(30 * dia)}, EstadoDesde: hace(1 * dia)}, LimpiezaNada},
		{"descartada apagada hace 10 días", EntradaLimpieza{Rol: RolDescartada, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(10 * dia)}, EstadoDesde: hace(10 * dia)}, LimpiezaDestruir},
		{"no disponible cuenta como apagado (sin ApagadoEn, por la columna)", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoNoDisponible}, EstadoDesde: hace(8 * dia)}, LimpiezaDestruir},
		{"apagado a mano en una tarjeta en curso nunca se destruye por tiempo", EntradaLimpieza{Rol: RolNinguno, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(90 * dia)}, EstadoDesde: hace(90 * dia)}, LimpiezaNada},
		{"sin fecha no se destruye a ciegas", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoApagado}}, LimpiezaNada},
		{"N configurado: 2 días", EntradaLimpieza{Rol: RolHecho, DestruirDias: 2, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(3 * dia)}, EstadoDesde: hace(3 * dia)}, LimpiezaDestruir},
		{"N configurado: 30 días", EntradaLimpieza{Rol: RolHecho, DestruirDias: 30, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(20 * dia)}, EstadoDesde: hace(20 * dia)}, LimpiezaNada},
		{"nunca destruir por tiempo", EntradaLimpieza{Rol: RolHecho, DestruirDias: NuncaDestruir, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(900 * dia)}, EstadoDesde: hace(900 * dia)}, LimpiezaNada},
		{"ya destruido (vacío) no hay nada", EntradaLimpieza{Rol: RolHecho, Entorno: Entorno{Estado: EntornoVacio, ApagadoEn: hace(30 * dia)}, EstadoDesde: hace(30 * dia)}, LimpiezaNada},

		// Al archivar.
		{"archivada con el entorno apagado", EntradaLimpieza{Archivada: true, Entorno: Entorno{Estado: EntornoApagado, ApagadoEn: hace(time.Hour)}}, LimpiezaDestruir},
		{"archivada con el entorno listo", EntradaLimpieza{Archivada: true, Entorno: Entorno{Estado: EntornoListo}}, LimpiezaDestruir},
		{"archivada con el entorno vacío", EntradaLimpieza{Archivada: true, Entorno: Entorno{Estado: EntornoVacio}}, LimpiezaNada},
		{"archivada con lo observado", EntradaLimpieza{Archivada: true, Entorno: Entorno{Estado: EntornoObservado}}, LimpiezaNada},
		{"archivada sin entorno", EntradaLimpieza{Archivada: true}, LimpiezaNada},
	}
	for _, c := range casos {
		c.e.Ahora = ahora
		if got := DecidirLimpieza(c.e); got != c.quiero {
			t.Errorf("%s: %q, quiero %q", c.nombre, got, c.quiero)
		}
	}
}

func TestTarjetaTerminada(t *testing.T) {
	for rol, quiero := range map[RolColumna]bool{RolHecho: true, RolDescartada: true, RolRevision: false, RolNinguno: false} {
		if got := TarjetaTerminada(rol); got != quiero {
			t.Errorf("TarjetaTerminada(%q) = %v", rol, got)
		}
	}
}
