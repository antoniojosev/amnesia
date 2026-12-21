package ejecutar

import (
	"encoding/binary"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// hzPorDefecto es USER_HZ en Linux para el espacio de usuario en todas las
// arquitecturas que se usan hoy; solo se usa si el kernel no dice otra cosa.
const hzPorDefecto = 100

// atClkTck es AT_CLKTCK del vector auxiliar del ELF: el kernel entrega ahí
// sysconf(_SC_CLK_TCK), sin necesidad de cgo.
const atClkTck = 17

var (
	hzUna sync.Once
	hzVal int64
)

// ticksPorSegundo es USER_HZ, la unidad en que /proc/<pid>/stat expresa el
// inicio del proceso. Se lee una vez del vector auxiliar del propio proceso
// (/proc/self/auxv, AT_CLKTCK, lo mismo que sysconf(_SC_CLK_TCK)); si no se puede,
// se asume el 100 de Linux.
func ticksPorSegundo() int64 {
	hzUna.Do(func() {
		hzVal = hzPorDefecto
		if runtime.GOOS != "linux" {
			return
		}
		if b, err := os.ReadFile("/proc/self/auxv"); err == nil {
			if hz := clkTckDeAuxv(b); hz > 0 {
				hzVal = hz
			}
		}
	})
	return hzVal
}

// clkTckDeAuxv busca AT_CLKTCK en el contenido de un auxv: pares (tipo, valor)
// de palabras nativas (4 u 8 bytes según la arquitectura). Devuelve 0 si no
// está o el auxv no se entiende.
func clkTckDeAuxv(b []byte) int64 {
	palabra := strconv.IntSize / 8
	for len(b) >= 2*palabra {
		tipo, valor := leerPalabra(b[:palabra]), leerPalabra(b[palabra:2*palabra])
		if tipo == atClkTck {
			if valor == 0 || valor > 1_000_000 {
				return 0 // absurdo: mejor el valor por defecto
			}
			return int64(valor)
		}
		if tipo == 0 { // AT_NULL: fin del vector
			return 0
		}
		b = b[2*palabra:]
	}
	return 0
}

func leerPalabra(b []byte) uint64 {
	if len(b) == 4 {
		return uint64(binary.NativeEndian.Uint32(b))
	}
	return binary.NativeEndian.Uint64(b)
}

// toleranciaMisma es cuánto pueden diferir dos horas de inicio del mismo proceso
// para considerarlo el mismo. En Linux ambas salen de los ticks de /proc, así
// que solo se tolera un tick de redondeo y la colisión por PID reutilizado exige
// que el proceso nuevo nazca en ese mismo tick. En otros sistemas, donde el
// inicio es el CreateTime de gopsutil, se usa toleranciaInicio.
func toleranciaMisma() int64 {
	if runtime.GOOS != "linux" {
		return toleranciaInicio
	}
	return 2 * 1000 / ticksPorSegundo() // dos ticks de margen
}

// idArranque identifica este arranque del sistema. En Linux es boot_id, un UUID
// nuevo en cada arranque; fuera de Linux no hay equivalente y es "" (ahí la
// hora de inicio va en epoch y ya distingue arranques).
func idArranque() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// deOtroArranque dice si el registro es de otro arranque del sistema. Entre
// arranques la pareja (PID, inicio) no identifica a nadie, así que una unidad
// de otro arranque se da por terminada y no se señala jamás. Un registro sin
// identidad en un sistema que sí la tiene no se puede verificar: cuenta como
// de otro arranque.
func (r registro) deOtroArranque() bool { return r.Arranque != idArranque() }

// inicioDeStat saca el inicio del proceso, en ms desde el arranque del sistema,
// del contenido de /proc/<pid>/stat (campo 22, en ticks).
func inicioDeStat(stat string) (int64, error) {
	i := strings.LastIndexByte(stat, ')') // el nombre puede llevar espacios y paréntesis
	if i < 0 {
		return 0, errors.New("stat inválido")
	}
	campos := strings.Fields(stat[i+1:])
	const posicion = 22 - 3 // tras el nombre empieza el campo 3 (estado)
	if len(campos) <= posicion {
		return 0, errors.New("stat incompleto")
	}
	t, err := strconv.ParseInt(campos[posicion], 10, 64)
	if err != nil {
		return 0, err
	}
	return t * 1000 / ticksPorSegundo(), nil
}

// inicioDe es la hora de inicio del proceso en una escala que no depende del
// reloj de pared. En Linux son ms desde el arranque del sistema, leídos de una
// sola fuente: los ticks de /proc/<pid>/stat. gopsutil CreateTime suma además la
// hora de arranque (btime), que sale del reloj de pared: si el reloj salta (WSL2
// se resincroniza con Windows, NTP corrige) el CreateTime de un proceso vivo se
// mueve segundos y un PID legítimo parecería otro. En otros sistemas es ms desde
// epoch (CreateTime).
func inicioDe(p *process.Process) (int64, error) {
	if runtime.GOOS != "linux" {
		return p.CreateTime()
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(int(p.Pid)) + "/stat")
	if err != nil {
		return 0, err
	}
	return inicioDeStat(string(b))
}

// inicioAhora es «ahora» en la misma escala que inicioDe. Sirve de hora de
// inicio cuando el proceso recién lanzado ya no se pudo leer (terminó antes).
func inicioAhora() int64 {
	if runtime.GOOS != "linux" {
		return time.Now().UnixMilli()
	}
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	seg, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0
	}
	return int64(seg * 1000)
}
