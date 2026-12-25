# Architektur- & Implementierungsplan: `lexmark-airprint-bridge`

Eine reine Go-basierte AirPrint-Brücke für den **Lexmark CX517de** (und kompatible Lexmark-Netzwerkdrucker), containerisiert als Multi-Arch Docker-Image und veröffentlicht über die **GitHub Container Registry (GHCR)**.

---

## 1. Ziele & abgestimmte Anforderungen

| Bereich | Entscheidung |
| --- | --- |
| **Architektur** | Reine Go-IPP- & mDNS-Bridge (kein CUPS/Avahi im Container, kein CGO nötig) |
| **Ausgangsprotokoll** | **IPP (Port 631)** als Standard, konfigurierbarer **RAW / JetDirect (Port 9100)** Fallback/Modus (inkl. PJL-Header für Job-Optionen) |
| **Eingangsformate** | `application/pdf`, `image/jpeg`, `image/urf` (Apple Raster), `image/pwg-raster` (PWG-Raster) |
| **Druckoptionen** | Farbe/Graustufen, Duplex (Simplex / Long-Edge / Short-Edge), Kopien, Papierformate (A4, Letter, etc.), **N-Up**, **Papierfächer-Auswahl** (`media-source` / `input-slot`) |
| **Discovery** | Automatische **mDNS** (`_ipp._tcp`, `_printer._tcp`) & **SNMP** (v1/v2c Printer-MIB) Erkennung im LAN ohne zwingende IP-Angabe; manuelle Überschreibung/Hinzufügen per Web-UI möglich |
| **Web-UI & Betrieb** | Umfangreiches Web-UI (`go:embed`, HTML/CSS/JS ohne Node-Build): erkannte Drucker, **Testdruck**, **Job-Historie**, **Live-Konfiguration** |
| **Persistenz & Auth** | `/data`-Volume (pure-Go SQLite oder atomare JSON-Dateien für Konfiguration & Job-Historie), optionaler Basic-Auth/Token-Schutz für das Web-UI |
| **Observability** | Strukturierte JSON/Text-Logs (`log/slog`), HTTP-Endpoints `/healthz`, `/readyz`, `/metrics` (Prometheus) |
| **CI/CD & Container** | Multi-Arch Image (`linux/amd64`, `linux/arm64`) auf Alpine/Distroless, GHCR, GitHub Releases (SemVer), SBOM & Provenance Attestation, Trivy-Vulnerability-Scan, Dependabot |

---

## 2. Systemarchitektur

```mermaid
flowchart LR
    subgraph Clients["AirPrint Clients (iOS / iPadOS / macOS)"]
        iOS["Apple Geräte"]
    end

    subgraph Bridge["lexmark-airprint-bridge (Docker, network_mode: host)"]
        mDNS_Adv["mDNS Advertiser\n(_ipp._tcp, _universal._sub)"]
        IPP_Srv["IPP / AirPrint Server\n(Port 8631 / 631)"]
        Pipeline["Format & Job Pipeline\n(PDF, JPEG, URF, PWG, N-Up)"]
        Backend["Printer Backend\n(IPP 631 / RAW 9100 + PJL)"]
        Discovery["Discovery Engine\n(mDNS + SNMP Scanner)"]
        WebUI["Web-UI & REST API\n(go:embed + /healthz /metrics)"]
        Store["Persistenz (/data)\n(Config + Job-Historie)"]
    end

    subgraph LAN["Lokales Netzwerk"]
        Lexmark["Lexmark CX517de\n(IPP :631 / RAW :9100 / SNMP :161)"]
    end

    iOS -- "Bonjour Discovery" --> mDNS_Adv
    iOS -- "IPP Print-Job\n(PDF/URF/PWG/JPEG)" --> IPP_Srv
    IPP_Srv --> Pipeline --> Backend --> Lexmark
    Discovery -. "mDNS / SNMP" .-> Lexmark
    Discovery --> Store
    IPP_Srv --> Store
    WebUI <--> Store
    WebUI --> Backend
    WebUI --> Discovery
```

### Wichtige Netzwerk-Voraussetzung
Damit mDNS/Bonjour-Multicast (`224.0.0.251:5353`) zwischen LAN und Container funktioniert, muss der Container im **Host-Netzwerkmodus** (`network_mode: host`) laufen (Alternativ: macvlan mit eigener LAN-IP).

---

## 3. Geplante Projektstruktur

```text
lexmark-airprint-bridge/
├── .github/
│   ├── dependabot.yml
│   └── workflows/
│       ├── ci.yml                # Lint, Test, Race, Build
│       └── release.yml           # Multi-Arch GHCR Push, SBOM, Attestation, Trivy, GitHub Release
├── cmd/
│   └── bridge/
│       └── main.go               # Einstiegspunkt, Signal-Handling, Wiring
├── internal/
│   ├── config/                   # ENV + persistente Live-Konfiguration (/data)
│   ├── discovery/                # mDNS-Browser & SNMP-Printer-MIB-Scanner
│   ├── mdns/                     # AirPrint Bonjour-Advertisement (_ipp._tcp + TXT Records)
│   ├── ipp/                      # IPP/2.0 Parser, Encoder, Server (Get-Printer-Attributes, Print-Job, Validate-Job, Cancel-Job)
│   ├── raster/                   # Pure-Go Decoder für URF (Apple Raster) & PWG-Raster + JPEG → PDF
│   ├── pdf/                      # PDF-Verarbeitung (N-Up Imposition, Seitenanzahl, Testdruck-PDF-Generator)
│   ├── backend/                  # Zieldrucker-Client: IPP (:631) & RAW (:9100 mit PJL), Fallback-Logik
│   ├── jobs/                     # Job-Queue, Status-Tracking, History-Ringbuffer
│   ├── store/                    # Persistenzschicht (/data) ohne CGO (JSON oder pure-Go SQLite)
│   └── web/                      # HTTP-Server, REST API, Auth-Middleware, Health/Metrics, go:embed Frontend
│       └── static/
│           ├── index.html
│           ├── app.js
│           └── styles.css
├── docs/
│   └── PLAN.md                   # Dieser Plan
├── Dockerfile                    # Multi-Stage, CGO_ENABLED=0, non-root, Distroless/Alpine
├── compose.yaml                  # Beispiel-Deployment mit network_mode: host & /data Volume
├── .golangci.yml                 # Linter-Konfiguration
├── go.mod
└── README.md
```

---

## 4. Kernmodule im Detail

### 4.1 AirPrint mDNS Advertiser (`internal/mdns`)
- Registriert pro aktivem Drucker einen `_ipp._tcp.local.` Dienst mit Subtyp `_universal._sub._ipp._tcp.local.`.
- Pflicht-TXT-Records für iOS/macOS AirPrint:
  - `txtvers=1`, `qtotal=1`, `rp=ipp/print/<id>`
  - `ty=Lexmark CX517de (AirPrint Bridge)`, `adminurl=http://<host>:<ui-port>/`
  - `pdl=application/pdf,image/urf,image/pwg-raster,image/jpeg`
  - `URF=W8,SRGB24,CP1,RS300-600,DM1,PQ4` (dynamisch an Druckerfähigkeiten angepasst)
  - `Color=T`, `Duplex=T`, `Copies=T`, `PaperMax=legal-A4`
  - `UUID=<stabile-uuid-pro-drucker>` (aus `/data` persistiert)

### 4.2 Discovery Engine (`internal/discovery`)
- **mDNS-Scan**: Lauscht auf `_ipp._tcp.local.` und `_printer._tcp.local.`, filtert/markiert Lexmark-Geräte (anhand Modell/TXT/OUI).
- **SNMP-Scan** (optionales Subnetz oder Broadcast, Port 161, v1/v2c): Fragt Printer-MIB (`1.3.6.1.2.1.43`) und Host-Resources-MIB (`hrDeviceDescr`) ab für:
  - Modellname, Seriennummer, Status (Ready/Busy/Paper Out/Error)
  - Tonerstände (CMYK)
  - Verfügbare Papierfächer (`prtInputTable`) und eingelegte Formate
- **Live-Aktualisierung**: Periodischer Hintergrund-Scan (konfigurierbares Intervall) + manueller „Jetzt scannen“-Button im Web-UI.
- **Fallback**: Manuelles Hinzufügen/Überschreiben einer Drucker-IP im Web-UI bleibt jederzeit möglich.

### 4.3 IPP / AirPrint Server (`internal/ipp`)
Unterstützte Operationen:
- `Get-Printer-Attributes` (liefert dynamisch unterstützte Formate, Farben, Duplex, `media-supported`, `media-source-supported`, `number-up-supported`, Druckerstatus)
- `Validate-Job`
- `Print-Job` / `Create-Job` + `Send-Document`
- `Get-Job-Attributes` / `Get-Jobs` / `Cancel-Job`

Unterstützte Job-Attribute:
- `copies`
- `print-color-mode` (`color`, `monochrome`, `auto`)
- `sides` (`one-sided`, `two-sided-long-edge`, `two-sided-short-edge`)
- `media` / `media-col` (A4, Letter, Legal, Envelope, ...)
- `media-source` (`auto`, `tray-1`, `tray-2`, `manual`, `bypass`, ...)
- `number-up` (1, 2, 4, 6, 9, 16)
- `print-quality` (draft, normal, high)

### 4.4 Format- & N-Up-Pipeline (`internal/raster` & `internal/pdf`)
- **`application/pdf`**: Wird direkt verarbeitet; bei `number-up > 1` wird eine N-Up-Imposition erzeugt (Pure-Go PDF-Bibliothek, z. B. `pdfcpu` oder leichtgewichtige Eigenlösung für XObject-Seitenplatzierung).
- **`image/jpeg`**: Direkt als PDF-Image-XObject eingebettet (verlustfrei, kein Re-Encoding), optional mit N-Up-Layout.
- **`image/urf` (Apple Raster)**: Pure-Go Decoder für `UNIRAST`-Header, Seitenheader (BitsPerPixel, ColorSpace, Duplex, DPI, Breite/Höhe) und PackBits-RLE-Komprimierung → Einbettung als PDF-Seite.
- **`image/pwg-raster` (PWG-Raster)**: Pure-Go Decoder für `RaS2`-Sync + Page-Header + PackBits-RLE → Einbettung als PDF-Seite.
- **Testdruck-Generator**: Erzeugt eine kompakte PDF-Testseite (CMYK-Farbbalken, Graustufenkeil, Randmarkierung, Metadaten wie Uhrzeit, gewähltes Fach, Duplex-Test).

### 4.5 Printer Backend (`internal/backend`)
- **Modus `ipp` (Standard)**: Sendet das finale PDF samt IPP-Attributen (`copies`, `sides`, `print-color-mode`, `media`, `media-source`) an `ipp://<drucker-ip>:631/ipp/print`.
- **Modus `raw` (Port 9100)**: Wrappt das PDF in **PJL-Befehle** (`@PJL SET COPIES=...`, `DUPLEX=...`, `BINDING=...`, `MEDIASOURCE=...`, `RENDERMODE=GRAYSCALE|COLOR`, `@PJL ENTER LANGUAGE = PDF`).
- **Auto-Fallback**: Wenn IPP fehlschlägt (z. B. Netzwerkfehler/Ablehnung des Attributs) und `fallback_to_raw: true` aktiv ist, erfolgt ein automatischer Retry über Port 9100 mit Protokollierung in der Job-Historie.

### 4.6 Web-UI & REST API (`internal/web`)
- Ausgeliefert via `go:embed` (kein Node/npm im Build nötig).
- Optionale Authentifizierung: Basic Auth oder Bearer Token (konfigurierbar über `AUTH_USER`/`AUTH_PASSWORD` oder `AUTH_TOKEN`; Standard: im LAN optional abschaltbar, deutlicher Hinweis in UI/Logs).
- Views:
  1. **Dashboard**: Erkannte Drucker, Status, Tonerstände (sofern via SNMP verfügbar), Schnell-Aktion *Testdruck* & *Jetzt scannen*.
  2. **Job-Historie**: Zeitstempel, Drucker, Client, Eingangsformat, Seitenanzahl, Optionen (Farbe/Duplex/N-Up/Fach), Backend (IPP/RAW), Dauer, Status/Fehlermeldung, Retry.
  3. **Testdruck**: Auswahl von Drucker, Papierfach, Farbe/Graustufen, Duplex, Format und Kopien.
  4. **Einstellungen (Live-Config)**: Discovery-Parameter, manuelle Drucker-Einträge, Backend-Modus (IPP/RAW/Fallback), AirPrint-Anzeigenamen, Log-Level, UI-Auth.
- Betriebsendpoints (ohne Auth oder separat konfigurierbar für Docker/K8s):
  - `GET /healthz` (Liveness)
  - `GET /readyz` (Readiness)
  - `GET /metrics` (Prometheus: Jobs gesamt/fehlgeschlagen, Druckdauer, Bytes, erkannte Drucker, aktive IPP-Sessions)

---

## 5. Persistenz (`/data`)

- **Speicherformat**: `CGO_ENABLED=0` kompatibel (z. B. pure-Go SQLite via `modernc.org/sqlite` für saubere Job-Historie mit Suche/Filter/Pagination + Settings-Tabelle, oder alternativ atomare JSON-Dateien für minimalen Footprint).
  - Empfehlung für die Umsetzung: **pure-Go SQLite (`modernc.org/sqlite`)** unter `/data/bridge.db`, da Job-Historie und Live-Config so sauber und transaktional verwaltet werden.
- **Sicherheit**: Keine sensiblen Zugangsdaten im Klartext in Logs; optionale Passwort-Hashes (bcrypt) in der Config.

---

## 6. Docker, GHCR & GitHub Actions

### 6.1 Dockerfile
- Multi-Stage-Build:
  1. `golang:1.24-alpine` (oder aktuelle stabile Go-Version) → `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"`
  2. `gcr.io/distroless/static-debian12:nonroot` (alternativ `alpine` falls Debug-Tools gewünscht)
- `VOLUME ["/data"]`
- `USER nonroot` (Hinweis: für Port 631 ohne root ggf. `8631` als Standard-IPP-Port oder `CAP_NET_BIND_SERVICE` dokumentieren; mDNS funktioniert auch unprivilegiert per multicast socket auf `5353` mit `SO_REUSEADDR`/`SO_REUSEPORT` bzw. ephem. Port).

### 6.2 GitHub Actions Workflows
1. **`.github/workflows/ci.yml`** (Push & Pull Request):
   - `go test -race ./...`
   - `golangci-lint`
   - Build-Check für `linux/amd64` und `linux/arm64`
2. **`.github/workflows/release.yml`** (Push auf `main` & Tags `v*.*.*`):
   - Docker Buildx Multi-Arch Build (`linux/amd64`, `linux/arm64`)
   - Push nach `ghcr.io/<owner>/<repo>` mit Tags (`latest`, `main`, SemVer `v1.2.3`, `1.2`, `sha-...`)
   - **SBOM** & **SLSA Provenance Attestation** (`actions/attest-build-provenance` / Buildx `sbom: true`, `provenance: true`)
   - **Trivy** Container-Scan (mit Upload als SARIF in GitHub Security Tab)
   - **GitHub Release** bei `v*.*.*`-Tags mit automatisch generierten Release Notes
3. **`.github/dependabot.yml`**:
   - Wöchentliche Updates für `gomod`, `docker` und `github-actions`.

---

## 7. Offene Details für den Implementierungsstart

Bevor das Scaffolding startet, müssen nur noch diese kleinen Defaults bestätigt bzw. beim Start gesetzt werden:
- **Go-Modulpfad**: z. B. `github.com/<owner>/lexmark-airprint-bridge` (kann bei Bedarf angepasst werden).
- **Persistenz-Wahl**: `modernc.org/sqlite` (pure-Go) vs. atomare JSON-Dateien.
- **IPP-Standardport im Container**: `8631` (non-root ohne Capabilities, per mDNS automatisch annonciert) oder `631` (mit `CAP_NET_BIND_SERVICE`).

---

## 8. Umsetzungsschritte (Meilensteine)

1. **Basis-Scaffolding & CI/CD**: `go.mod`, Verzeichnisstruktur, `Dockerfile`, `compose.yaml`, `ci.yml`, `release.yml`, `dependabot.yml`, `.golangci.yml`.
2. **Config, Store, Logging & Health/Metrics**: `/data`-Persistenz, `slog`, `/healthz`, `/readyz`, `/metrics`.
3. **Discovery & mDNS Advertisement**: mDNS-Scanner, SNMP-Scanner (Printer-MIB/Toner/Fächer), AirPrint-mDNS-Advertiser.
4. **IPP-Server & Printer-Backends**: IPP/2.0-Server + IPP-Client (`:631`) + RAW-Client (`:9100` mit PJL) + Fallback-Logik.
5. **Format- & N-Up-Pipeline**: JPEG→PDF, URF-Decoder→PDF, PWG-Raster-Decoder→PDF, N-Up-Imposition, Testdruck-PDF-Generator.
6. **Web-UI & REST API**: Eingebettetes Frontend mit Dashboard, Testdruck, Job-Historie, Live-Konfiguration und optionalem Auth-Schutz.
7. **Tests & Verifikation**: Unit-Tests für IPP-Encoding/Decoding, URF/PWG-Decoder, PJL-Header, N-Up und Discovery-Parser + lokaler Docker-Build-Test.
