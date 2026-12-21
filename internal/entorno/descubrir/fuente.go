package descubrir

import "context"

// proceso es una fila de la tabla de procesos.
type proceso struct {
	pid, ppid int
	cwd       string // vacío si no se pidió o no se pudo leer
	// inicio es el instante de arranque (ms desde la época); con el pid
	// identifica una vida del proceso. 0 si no se pidió o no se pudo leer.
	inicio int64
}

// escucha es un socket TCP en LISTEN. pid 0 = no se sabe de quién es (de otro
// usuario, de un contenedor o el sistema no lo dice).
type escucha struct {
	puerto int
	local  string // dirección de escucha ("" o 0.0.0.0 o :: = cualquiera)
	pid    int
}

// detalle es lo que se muestra de un miembro y solo se lee de los que lo son.
type detalle struct {
	nombre, comando string
	cpu             float64
	memoria         uint64
}

// fuente es lo que descubrir necesita del sistema operativo; los tests la
// sustituyen para probar la lógica sin depender de los procesos reales.
type fuente interface {
	// Procesos lista todos los procesos visibles; si conCwd, con su directorio,
	// y si conInicio, con su instante de arranque.
	Procesos(ctx context.Context, conCwd, conInicio bool) ([]proceso, error)
	// Escuchas lista los sockets TCP en escucha con su dueño cuando se sabe.
	Escuchas(ctx context.Context) ([]escucha, error)
	Detalle(ctx context.Context, pid int) detalle
	// Variables lee varias variables del entorno con el que arrancó el proceso,
	// en el orden pedido. legible dice si el sistema dejó leer su entorno (otro
	// usuario, un proceso que terminó o un sistema que no lo ofrece no lo son);
	// si lo es y una variable no existe, su valor es "".
	Variables(ctx context.Context, pid int, nombres ...string) (valores []string, legible bool)
}
