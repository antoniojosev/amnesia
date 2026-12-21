package main

import (
	"log/slog"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/entorno/lan"
)

// montarRed arma la exposición de los entornos en la red local (E3.4): solo
// funciona con permitir_red; escucha en la IP de la red local (la de ip_red, que
// debe ser local, o la que elige lan.IPLAN: la privada de una interfaz real y
// activa, con preferencia 192.168/16, luego 10/8 y luego 172.16/12) y se retira
// cuando el entorno se apaga (down o destroy) o desaparece.
func montarRed(cfg config.Config, tr *app.Trabajo) *app.RedEntorno {
	g := &lan.Gestor{Log: slog.Default()}
	if cfg.IPRed != "" {
		ip := cfg.IPRed
		g.IP = func() (string, error) { return ip, nil }
	}
	red := &app.RedEntorno{Trabajo: tr, Gestor: g, Permitida: cfg.PermitirRed}
	if tr.Entornos != nil {
		tr.Entornos.AlApagar = red.Apagar
	}
	tr.RedDe = red.RedDe
	return red
}
