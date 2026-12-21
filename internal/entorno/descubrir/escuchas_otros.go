//go:build !darwin

package descubrir

import (
	"context"

	gnet "github.com/shirou/gopsutil/v4/net"
)

// Escuchas lee los sockets TCP en LISTEN con gopsutil. En Linux sale de
// /proc/net/tcp{,6} y los descriptores de cada proceso: solo ve de quién son
// los de procesos del mismo usuario (el resto sale con pid 0).
func (soReal) Escuchas(ctx context.Context) ([]escucha, error) {
	cs, err := gnet.ConnectionsWithContext(ctx, "tcp")
	if err != nil {
		return nil, err
	}
	var out []escucha
	for _, c := range cs {
		if c.Status != "LISTEN" || c.Laddr.Port == 0 {
			continue
		}
		out = append(out, escucha{puerto: int(c.Laddr.Port), local: c.Laddr.IP, pid: int(c.Pid)})
	}
	return out, nil
}
