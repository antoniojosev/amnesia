package lan

import (
	"errors"
	"fmt"
	"net"
	"strings"
)

// ErrSinIP: este equipo no tiene una IP de red local donde exponer el entorno.
var ErrSinIP = errors.New("no hay una IP de red local en este equipo")

// cgnat es 100.64.0.0/10: el rango de las VPN de malla (Tailscale y similares).
// No es privado en el sentido de RFC 1918, pero tampoco es público: solo se
// acepta si la persona lo fija a mano con ip_red.
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// ErrIPNoLocal: la IP pedida no es de una red local.
var ErrIPNoLocal = errors.New("la IP no es de una red local")

// ValidarIP comprueba que ip es una IP concreta de una red local donde se puede
// escuchar: privada (192.168/16, 10/8, 172.16/12, fc00::/7), loopback, de enlace
// local o del rango de las VPN de malla (100.64/10). Rechaza 0.0.0.0 y «::»
// (abrirían todas las interfaces) y cualquier IP pública: exponer un entorno en
// Internet no es «red local». Devuelve la IP en su forma canónica.
func ValidarIP(ip string) (string, error) {
	p := net.ParseIP(strings.TrimSpace(ip))
	if p == nil || p.IsUnspecified() {
		return "", fmt.Errorf("%w: %q no es una IP concreta (ni 0.0.0.0 ni ::)", ErrSinIP, ip)
	}
	if !esLocal(p) {
		return "", fmt.Errorf("%w: %s es una IP pública; usa una privada (192.168.x.x, 10.x.x.x, 172.16-31.x.x), de enlace local o de una VPN de malla (100.64.0.0/10)", ErrIPNoLocal, p)
	}
	return p.String(), nil
}

func esLocal(ip net.IP) bool {
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip)
}

// direccionIface es una dirección de una interfaz de red, antes de elegir.
type direccionIface struct {
	Iface string
	IP    net.IP
	Flags net.Flags
}

// prefijos de interfaces virtuales (contenedores, puentes, VPN de malla) que
// no son «la red local» a la que se conecta un teléfono.
var prefijosVirtuales = []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "cali", "podman", "lxc", "vmnet", "vboxnet", "tailscale", "utun", "awdl", "llw", "bridge"}

// IPLAN devuelve la IP privada de la red local de este equipo (la que usaría un
// teléfono en el mismo Wi-Fi). Solo se consideran direcciones privadas
// (RFC 1918): exponer un entorno en una IP pública no es «red local». Si hay
// varias, gana la de 192.168/16, luego 10/8 y luego 172.16/12. Con otra
// interfaz, o sin ninguna, se fija con `ip_red` en config.yaml.
func IPLAN() (string, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrSinIP, err)
	}
	var cs []direccionIface
	for _, i := range ifs {
		as, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok {
				cs = append(cs, direccionIface{Iface: i.Name, IP: n.IP, Flags: i.Flags})
			}
		}
	}
	return elegirIP(cs)
}

// elegirIP elige entre las direcciones dadas (ver IPLAN).
func elegirIP(cs []direccionIface) (string, error) {
	mejor, rangoMejor := "", 99
	for _, c := range cs {
		if c.Flags&net.FlagUp == 0 || c.Flags&net.FlagLoopback != 0 {
			continue
		}
		ip4 := c.IP.To4()
		if ip4 == nil || !ip4.IsPrivate() {
			continue
		}
		if virtual(c.Iface) {
			continue
		}
		r := 2
		switch {
		case ip4[0] == 192:
			r = 0
		case ip4[0] == 10:
			r = 1
		}
		if r < rangoMejor {
			mejor, rangoMejor = ip4.String(), r
		}
	}
	if mejor == "" {
		return "", fmt.Errorf("%w: no hay una interfaz activa con una dirección privada (192.168.x.x, 10.x.x.x o 172.16-31.x.x); fija la que quieras con `ip_red` en config.yaml", ErrSinIP)
	}
	return mejor, nil
}

func virtual(nombre string) bool {
	n := strings.ToLower(nombre)
	for _, p := range prefijosVirtuales {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}
