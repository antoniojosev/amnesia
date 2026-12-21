package descubrir

import (
	"context"
	"strings"

	"github.com/shirou/gopsutil/v4/process"
)

// soReal lee el sistema con gopsutil (Linux, macOS y el resto). Los sockets en
// escucha se leen en escuchas_*.go, porque en macOS gopsutil sin cgo no los da.
type soReal struct{}

func (soReal) Procesos(ctx context.Context, conCwd, conInicio bool) ([]proceso, error) {
	ps, err := process.ProcessesWithContext(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]proceso, 0, len(ps))
	for _, p := range ps {
		ppid, err := p.PpidWithContext(ctx)
		if err != nil { // terminó entre listar y leer, o no es legible
			continue
		}
		pr := proceso{pid: int(p.Pid), ppid: int(ppid)}
		if conCwd {
			pr.cwd, _ = p.CwdWithContext(ctx)
		}
		if conInicio {
			pr.inicio, _ = p.CreateTimeWithContext(ctx)
		}
		out = append(out, pr)
	}
	return out, nil
}

func (soReal) Variables(ctx context.Context, pid int, nombres ...string) ([]string, bool) {
	p, err := process.NewProcessWithContext(ctx, int32(pid))
	if err != nil {
		return nil, false
	}
	env, err := p.EnvironWithContext(ctx)
	if err != nil {
		return nil, false
	}
	valores := make([]string, len(nombres))
	for i, n := range nombres {
		prefijo := n + "="
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, prefijo); ok {
				valores[i] = v
				break
			}
		}
	}
	return valores, true
}

func (soReal) Detalle(ctx context.Context, pid int) detalle {
	p, err := process.NewProcessWithContext(ctx, int32(pid))
	if err != nil {
		return detalle{}
	}
	var d detalle
	d.nombre, _ = p.NameWithContext(ctx)
	d.comando, _ = p.CmdlineWithContext(ctx)
	if c, err := p.CPUPercentWithContext(ctx); err == nil {
		d.cpu = c
	}
	if m, err := p.MemoryInfoWithContext(ctx); err == nil && m != nil {
		d.memoria = m.RSS
	}
	return d
}
