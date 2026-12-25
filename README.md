# lexmark-airprint-bridge

Reine Go-basierte AirPrint-Brücke für den **Lexmark CX517de** (und kompatible Lexmark-Netzwerkdrucker) — ohne CUPS, ohne Avahi und ohne CGO. Läuft als schlanker Multi-Arch Docker-Container (`linux/amd64` & `linux/arm64`) über die **GitHub Container Registry (GHCR)**.

## Features

- **Reine Go-IPP/2.0- & mDNS-Bridge** (0 externe Abhängigkeiten)
- **Ausgangsprotokolle**: IPP (`:631`) als Standard mit optionalem **RAW / JetDirect (`:9100` + PJL-Header)** Modus & automatischem Fallback
- **Eingangsformate**: `application/pdf`, `image/jpeg`, `image/urf` (Apple Raster), `image/pwg-raster` (PWG-Raster)
- **Druckoptionen**: Farbe/Graustufen, Duplex (Long-Edge/Short-Edge), Kopien, Papierformate (A4, A5, Letter, Legal, …), **N-Up** (1/2/4/6/9/16) und **Papierfächer-Auswahl**
- **Automatische LAN-Erkennung**: mDNS (`_ipp._tcp`, `_printer._tcp`) + SNMP v2c (Printer-MIB für Modell, Status, Tonerstände & Fächer)
- **Integriertes Web-UI (`go:embed`)**: Drucker-Dashboard, Testdruck-Generator, Job-Historie, Live-Konfiguration & optionaler Basic-Auth/Token-Schutz
- **Observability**: Strukturierte `slog`-Logs, `/healthz`, `/readyz`, `/metrics` (Prometheus)
- **CI/CD**: GitHub Actions für Test/Vet/Lint, Multi-Arch GHCR-Push, SBOM & Provenance Attestation, Trivy-Scan, GitHub Releases und Dependabot

## Schnellstart (Docker Compose)

```bash
docker compose up -d
```

Danach ist das Web-UI erreichbar unter `http://<host>:8080`.
Der IPP/AirPrint-Server läuft standardmäßig auf Port `8631` und wird automatisch per mDNS (`_universal._sub._ipp._tcp.local.`) angekündigt.

> **Hinweis:** Für mDNS/Bonjour-Multicast (`224.0.0.251:5353`) ist `network_mode: host` (oder `macvlan`) erforderlich.

## Wichtige Umgebungsvariablen

| Variable | Standard | Beschreibung |
| --- | --- | --- |
| `DATA_DIR` | `/data` | Persistenzverzeichnis für `config.json` und `jobs.json` |
| `IPP_PORT` | `8631` | Port des IPP/AirPrint-Servers |
| `HTTP_PORT` | `8080` | Port für Web-UI, REST API, `/healthz`, `/readyz`, `/metrics` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `LOG_FORMAT` | `json` | `json` oder `text` |
| `DISCOVERY_ENABLED` | `true` | Automatische mDNS/SNMP-Erkennung aktivieren |
| `DISCOVERY_INTERVAL` | `5m` | Intervall für Hintergrund-Scans |
| `SNMP_SUBNET` | *(leer)* | Optionales CIDR für aktiven SNMP-Scan (z. B. `192.168.1.0/24`) |
| `SNMP_COMMUNITY` | `public` | SNMP v2c Community |
| `AUTH_USER` / `AUTH_PASSWORD` | *(leer)* | Optionaler Basic-Auth-Schutz fürs Web-UI |
| `AUTH_TOKEN` | *(leer)* | Optionaler Bearer-/Header-Token (`X-API-Token`) |

## Lokale Entwicklung & Tests

```bash
go test -race ./...
go vet ./...
CGO_ENABLED=0 go build ./cmd/bridge
```

## Dokumentation

Siehe [docs/PLAN.md](docs/PLAN.md) für den detaillierten Architektur- und Implementierungsplan.
