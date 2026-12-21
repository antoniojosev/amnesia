---
id: LS-007
tablero: ls
titulo: 'Filtrar el mapa: por estado'
tipo: trabajo
estado: revision
responsable: ana
prioridad: alta
etiquetas: [mapa, contrato]
origen:
  tipo: import
  url: md:BE-007
repos:
  - repo: api-server
    rama: feat/mapa
    base: main
    pr_qa: 12
    pr_main: [15, 16]
  - repo: app-movil
    rama: feat/mapa-ui
    base: develop
entorno:
  tipo: docker
  slug: ls-007
  estado: listo
despliegue:
  qa: "2026-10-05"
depende_de: [LS-002]
bloquea: [LS-009]
bloqueada: true
espera_a: [luis]
decisiones_dec: [DEC-002]
relacionadas:
  - {tipo: relacionada, tarjeta: LS-003}
spec_refs: [F-02]
creada: "2026-10-04T09:30:00Z"
actualizada: "2026-10-04T12:30:00Z"
---

# LS-007 Filtrar el mapa: por estado

## Qué

_spec v2_

Mostrar solo usuarios del mismo estado.
Si no hay estado, radio de 5 km.

## Hecho cuando

- [x] Filtra por estado
- [ ] Radio de 5 km

## Historial de spec

- v1 2026-10-04T09:30:00Z persona:ana: primera versión
- v2 2026-10-04T10:30:00Z agente:s1(ana): (motivo pendiente)

## Bitácora

- 2026-10-04T09:30:00Z persona:ana: creada
- 2026-10-04T11:30:00Z commit:abc1234: feat: filtro
  segunda línea

## Decisiones

### Radio fijo

_2026-10-04T09:30:00Z persona:luis_

**Por qué:** Más simple

**Alternativas:**

- Radio configurable
- Sin radio

## Problemas

- 2026-10-04T09:30:00Z persona:ana: falla con estado nulo

## Sesiones

- claude s1 @otro-host · 2026-10-04T09:30:00Z → 2026-10-04T10:30:00Z · terminada
- claude s2 · 2026-10-04T12:30:00Z → en curso
