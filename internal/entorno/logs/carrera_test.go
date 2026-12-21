//go:build race

package logs

// conCarrera es verdadero con el detector de carreras, que multiplica los
// tiempos y hace inútil un presupuesto de milisegundos.
const conCarrera = true
