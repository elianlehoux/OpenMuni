# syntax=docker/dockerfile:1
#
# Imagen única de OpenMuni: trae los binarios de la plataforma, el router, el
# adaptador, la herramienta de conformidad y el sistema legado simulado (solo
# para la demo). Por defecto arranca la plataforma; los demás se eligen con
# --entrypoint (ver deploy/docker-compose.yml).
#
#   docker build -f deploy/Dockerfile -t openmuni .
#
# Etapa final distroless/static: sin shell ni gestor de paquetes, con los
# certificados raíz (para hablar https con otros organismos) y usuario sin
# privilegios (65532). La zona horaria va embebida en el binario (time/tzdata).

ARG GO_VERSION=1.26.12

FROM golang:${GO_VERSION}-bookworm AS compilar
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
RUN go build -ldflags="-s -w" -o /salida/ \
      ./cmd/openmuni-plataforma \
      ./cmd/openmuni-router \
      ./cmd/openmuni-adaptador \
      ./cmd/openmuni-conformidad \
      ./cmd/sistema-legado \
 && mkdir -p /salida/datos

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.title="OpenMuni" \
      org.opencontainers.image.description="Plataforma, router y adaptador MCP para organismos públicos" \
      org.opencontainers.image.licenses="AGPL-3.0-or-later"
COPY --from=compilar /salida/openmuni-plataforma /salida/openmuni-router /salida/openmuni-adaptador /salida/openmuni-conformidad /salida/sistema-legado /usr/local/bin/
# /datos es del usuario sin privilegios: ahí van las bases SQLite (montar un volumen).
COPY --from=compilar --chown=65532:65532 /salida/datos /datos
COPY semillas /openmuni/semillas
COPY config /openmuni/config
COPY conectores /openmuni/conectores
WORKDIR /openmuni
USER 65532:65532
ENV OPENMUNI_DB=/datos/openmuni.db \
    OPENMUNI_ADDR=:8080
EXPOSE 8080
VOLUME ["/datos"]
ENTRYPOINT ["/usr/local/bin/openmuni-plataforma"]
CMD ["-semilla", "/openmuni/semillas/libertador-san-martin.json"]
