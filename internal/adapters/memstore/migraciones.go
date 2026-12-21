package memstore

import (
	"database/sql"
	"errors"
	"fmt"
)

// versionEsquema es la versión actual del esquema; migrar() la sube paso a paso.
const versionEsquema = 6

// pasos son las migraciones, numeradas por posición (pasos[0] es la v1). Una
// migración ya publicada no se edita: se agrega otra.
var pasos = []string{
	// v1: sesiones, turnos, observaciones (con FTS5), hilos, temas y lo que
	// necesitan el paquete de contexto y el decaimiento.
	//
	// Las tablas con FTS de contenido externo tienen una clave entera propia
	// (rid): FTS5 se enlaza por rowid, y el rowid implícito de una tabla con clave
	// de texto puede cambiar con VACUUM y descuadrar el índice.
	//
	// Fechas en milisegundos Unix UTC (0 = sin fecha); listas como arreglo JSON.
	`CREATE TABLE sesiones (
		id TEXT PRIMARY KEY,
		workspace TEXT NOT NULL,
		host TEXT NOT NULL DEFAULT '',
		repo TEXT NOT NULL DEFAULT '',
		dir TEXT NOT NULL DEFAULT '',
		rama TEXT NOT NULL DEFAULT '',
		herramienta TEXT NOT NULL,
		origen TEXT NOT NULL,
		hilo TEXT NOT NULL DEFAULT '',
		tablero TEXT NOT NULL DEFAULT '',
		tarjeta TEXT NOT NULL DEFAULT '',
		terminal TEXT NOT NULL DEFAULT '',
		config_dir TEXT NOT NULL DEFAULT '',
		transcript TEXT NOT NULL DEFAULT '',
		inicio INTEGER NOT NULL,
		fin INTEGER NOT NULL DEFAULT 0,
		resultado TEXT NOT NULL DEFAULT '',
		cierre TEXT NOT NULL DEFAULT '',
		resumen TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX sesiones_ws ON sesiones (workspace, inicio DESC);
	CREATE INDEX sesiones_repo ON sesiones (workspace, repo, inicio DESC);
	CREATE INDEX sesiones_hilo ON sesiones (hilo, inicio DESC) WHERE hilo <> '';
	CREATE INDEX sesiones_tarjeta ON sesiones (tablero, tarjeta, inicio) WHERE tarjeta <> '';

	CREATE TABLE turnos (
		rid INTEGER PRIMARY KEY,
		sesion TEXT NOT NULL,
		n INTEGER NOT NULL,
		ts INTEGER NOT NULL DEFAULT 0,
		prompt TEXT NOT NULL DEFAULT '',
		respuesta TEXT NOT NULL DEFAULT '',
		archivos TEXT NOT NULL DEFAULT '[]',
		UNIQUE (sesion, n)
	);
	CREATE VIRTUAL TABLE turnos_fts USING fts5(
		prompt, respuesta,
		content = 'turnos', content_rowid = 'rid',
		tokenize = 'unicode61 remove_diacritics 2'
	);
	CREATE TRIGGER turnos_ai AFTER INSERT ON turnos BEGIN
		INSERT INTO turnos_fts (rowid, prompt, respuesta) VALUES (new.rid, new.prompt, new.respuesta);
	END;
	CREATE TRIGGER turnos_ad AFTER DELETE ON turnos BEGIN
		INSERT INTO turnos_fts (turnos_fts, rowid, prompt, respuesta) VALUES ('delete', old.rid, old.prompt, old.respuesta);
	END;
	CREATE TRIGGER turnos_au AFTER UPDATE ON turnos BEGIN
		INSERT INTO turnos_fts (turnos_fts, rowid, prompt, respuesta) VALUES ('delete', old.rid, old.prompt, old.respuesta);
		INSERT INTO turnos_fts (rowid, prompt, respuesta) VALUES (new.rid, new.prompt, new.respuesta);
	END;

	CREATE TABLE observaciones (
		rid INTEGER PRIMARY KEY,
		id TEXT NOT NULL UNIQUE,
		workspace TEXT NOT NULL,
		ts INTEGER NOT NULL,
		autor TEXT NOT NULL,
		tipo TEXT NOT NULL,
		tema TEXT NOT NULL DEFAULT '',
		estado TEXT NOT NULL DEFAULT 'vigente',
		repo TEXT NOT NULL DEFAULT '',
		tarjeta TEXT NOT NULL DEFAULT '',
		hilo TEXT NOT NULL DEFAULT '',
		sesion TEXT NOT NULL DEFAULT '',
		titulo TEXT NOT NULL,
		texto TEXT NOT NULL DEFAULT '',
		archivos TEXT NOT NULL DEFAULT '[]',
		reemplaza TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX obs_ws ON observaciones (workspace, estado, ts DESC);
	CREATE INDEX obs_repo ON observaciones (workspace, repo, tipo, estado, ts DESC);
	CREATE INDEX obs_tema ON observaciones (workspace, tema, repo) WHERE tema <> '';
	CREATE INDEX obs_tarjeta ON observaciones (tarjeta, ts) WHERE tarjeta <> '';
	CREATE INDEX obs_hilo ON observaciones (hilo, ts) WHERE hilo <> '';
	CREATE INDEX obs_sesion ON observaciones (sesion, ts) WHERE sesion <> '';
	CREATE INDEX obs_autor ON observaciones (workspace, autor);
	CREATE VIRTUAL TABLE observaciones_fts USING fts5(
		titulo, texto, tema,
		content = 'observaciones', content_rowid = 'rid',
		tokenize = 'unicode61 remove_diacritics 2'
	);
	CREATE TRIGGER obs_ai AFTER INSERT ON observaciones BEGIN
		INSERT INTO observaciones_fts (rowid, titulo, texto, tema) VALUES (new.rid, new.titulo, new.texto, new.tema);
	END;
	CREATE TRIGGER obs_ad AFTER DELETE ON observaciones BEGIN
		INSERT INTO observaciones_fts (observaciones_fts, rowid, titulo, texto, tema) VALUES ('delete', old.rid, old.titulo, old.texto, old.tema);
	END;
	CREATE TRIGGER obs_au AFTER UPDATE ON observaciones BEGIN
		INSERT INTO observaciones_fts (observaciones_fts, rowid, titulo, texto, tema) VALUES ('delete', old.rid, old.titulo, old.texto, old.tema);
		INSERT INTO observaciones_fts (rowid, titulo, texto, tema) VALUES (new.rid, new.titulo, new.texto, new.tema);
	END;

	CREATE TABLE hilos (
		id TEXT PRIMARY KEY,
		workspace TEXT NOT NULL,
		nombre TEXT NOT NULL,
		repos TEXT NOT NULL DEFAULT '[]',
		estado TEXT NOT NULL,
		creado INTEGER NOT NULL,
		cerrado INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX hilos_ws ON hilos (workspace, estado, creado DESC);

	CREATE TABLE temas (
		workspace TEXT NOT NULL,
		clave TEXT NOT NULL,
		descripcion TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (workspace, clave)
	) WITHOUT ROWID;

	-- Cuántas veces se recuperó cada observación (decaimiento, M2) y en qué sesión.
	CREATE TABLE recuperaciones (
		observacion TEXT NOT NULL,
		sesion TEXT NOT NULL,
		ts INTEGER NOT NULL
	);
	CREATE INDEX recuperaciones_obs ON recuperaciones (observacion);

	-- Qué observaciones ya recibió cada sesión (para no repetirlas).
	CREATE TABLE enviadas (
		sesion TEXT NOT NULL,
		observacion TEXT NOT NULL,
		PRIMARY KEY (sesion, observacion)
	) WITHOUT ROWID;`,

	// v2: avisos del canal (lo que le pasó a lo que una sesión sigue y aún no
	// sabe). Estado: pendiente (entregado = 0 y descartado = 0), entregado
	// (entregado > 0; resumido = 1 si solo fue en la línea de resumen) o
	// descartado. Fechas en milisegundos Unix UTC.
	`CREATE TABLE avisos (
		id TEXT PRIMARY KEY,
		sesion TEXT NOT NULL,
		tipo TEXT NOT NULL,
		clave TEXT NOT NULL,
		prioridad TEXT NOT NULL,
		resumen TEXT NOT NULL,
		ref TEXT NOT NULL DEFAULT '',
		fecha INTEGER NOT NULL,
		entregado INTEGER NOT NULL DEFAULT 0,
		resumido INTEGER NOT NULL DEFAULT 0,
		descartado INTEGER NOT NULL DEFAULT 0,
		cuenta INTEGER NOT NULL DEFAULT 1,
		datos TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX avisos_sesion ON avisos (sesion, fecha);
	CREATE INDEX avisos_pendientes ON avisos (sesion, clave) WHERE entregado = 0 AND descartado = 0;`,

	// v3: registro de los bloques de contexto (entorno, terminales, relevo,
	// memoria) que amnesia le ofrece a cada sesión y de cuáles usó. Una fila es
	// una entrega (usado_por vacío, con sus tokens) o un uso posterior
	// (usado_por = herramienta | archivo | aviso, tokens 0). Fecha en milisegundos
	// Unix UTC.
	`CREATE TABLE bloques_contexto (
		id TEXT PRIMARY KEY,
		sesion TEXT NOT NULL,
		bloque TEXT NOT NULL,
		tokens INTEGER NOT NULL DEFAULT 0,
		fecha INTEGER NOT NULL,
		usado_por TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX bloques_contexto_sesion ON bloques_contexto (sesion, bloque, fecha);
	CREATE INDEX bloques_contexto_fecha ON bloques_contexto (fecha);`,

	// v4: el hilo de trabajo. Carpeta donde se trabaja, resumen de lo último,
	// herramienta de la sesión más reciente y desde cuándo está archivado por falta
	// de actividad (0 = a la vista). Las bases anteriores quedan con los valores
	// vacíos: ningún hilo existente cambia de comportamiento.
	`ALTER TABLE hilos ADD COLUMN carpeta TEXT NOT NULL DEFAULT '';
	ALTER TABLE hilos ADD COLUMN resumen TEXT NOT NULL DEFAULT '';
	ALTER TABLE hilos ADD COLUMN ultimo_agente TEXT NOT NULL DEFAULT '';
	ALTER TABLE hilos ADD COLUMN archivado INTEGER NOT NULL DEFAULT 0;`,

	// v5: la última vez que se le asignó una sesión al hilo (0 = nunca). El barrido
	// de inactivos la cuenta como actividad, como el inicio o el fin de una sesión.
	`ALTER TABLE hilos ADD COLUMN tocado INTEGER NOT NULL DEFAULT 0;`,

	// v6: el hilo como entidad. Número correlativo por workspace (con el prefijo
	// del tablero forma la clave «NUB-H12»): los hilos que ya había lo reciben en
	// orden de creación. El estado «cerrado» pasa a llamarse «confirmado» (se suma
	// «terminado»: el agente lo dio por hecho y falta que la persona lo confirme).
	`ALTER TABLE hilos ADD COLUMN numero INTEGER NOT NULL DEFAULT 0;
	UPDATE hilos SET numero = (SELECT count(*) FROM hilos h2 WHERE h2.workspace = hilos.workspace
		AND (h2.creado < hilos.creado OR (h2.creado = hilos.creado AND h2.id <= hilos.id)));
	UPDATE hilos SET estado = 'confirmado' WHERE estado = 'cerrado';
	CREATE INDEX hilos_numero ON hilos (workspace, numero);`,
}

// migrar lleva el esquema a versionEsquema. Cada paso corre en su transacción y
// deja la versión anotada en meta.
func migrar(db *sql.DB) error {
	if len(pasos) != versionEsquema {
		return fmt.Errorf("memstore: %d migraciones declaradas y versionEsquema=%d", len(pasos), versionEsquema)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS meta (clave TEXT PRIMARY KEY, valor TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("crear meta: %w", err)
	}
	var v int
	err := db.QueryRow(`SELECT CAST(valor AS INTEGER) FROM meta WHERE clave='version_esquema'`).Scan(&v)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("leer versión de esquema: %w", err)
	}
	if v > versionEsquema {
		return fmt.Errorf("la memoria es de esquema v%d, este binario solo entiende hasta v%d", v, versionEsquema)
	}
	for i := v; i < len(pasos); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(pasos[i]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migración v%d: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO meta (clave, valor) VALUES ('version_esquema', ?)
			ON CONFLICT(clave) DO UPDATE SET valor=excluded.valor`, fmt.Sprint(i+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
