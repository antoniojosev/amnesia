package domain

// Reglas puras de los commits (plan de memoria §10): qué modo del workspace
// instala ganchos en el repo, qué commits son de una tarjeta y cuándo el primero
// la hace avanzar.
//
// amnesia crea el worktree y la rama de cada tarjeta, así que todo commit de
// esa rama (los alcanzables desde su HEAD y no desde su base: `base..HEAD`) es
// de esa tarjeta, sin necesidad de ninguna marca en el mensaje. Por eso el modo
// invisible no deja rastro en el repo y aun así la tarjeta avanza y registra sus
// commits.

// InstalaGanchoDeCommit dice si, en este modo de commits, `amnesia setup repo`
// instala el gancho post-commit del repo. Solo el modo visible lo hace; el
// invisible (el defecto, también con el modo vacío) no toca el repo: ni ganchos
// ni archivos de amnesia.
func InstalaGanchoDeCommit(modo string) bool { return modo == CommitsVisible }

// ColumnaEnCurso es la columna (id) a la que lleva el primer commit de una tarjeta.
//
// Pendiente: cuando el tablero sea editable, esto debería resolverse por el rol
// `in-progress` (RolEnCurso) con tab.ConRol, no por un id fijo. Hoy el id es
// el de ColumnasBase y los tableros existentes lo conservan.
const ColumnaEnCurso = "en-curso"

// AvanceDePrimerCommit decide a qué columna pasa una tarjeta que acaba de
// recibir su primer commit en la rama: a «en-curso» si estaba en una columna
// anterior del flujo (backlog, por-hacer…) y esa columna existe. Una tarjeta que
// ya está en en-curso o más adelante, o fuera del flujo (columna desconocida, o
// una con rol: in-progress, review, done, discarded), no se mueve: un commit solo avanza.
func (t Tablero) AvanceDePrimerCommit(estado string) (destino string, ok bool) {
	destino = ColumnaEnCurso
	dst := t.Indice(destino)
	i := t.Indice(estado)
	if dst < 0 || i < 0 || i >= dst || t.Columnas[i].Rol.Normalizar() != RolNinguno {
		return "", false
	}
	return destino, true
}
