# Compila na arquitetura de quem constrói e gera para a do destino.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
ARG TARGETARCH
# Os dois programas vão na imagem: o painel os entrega aos outros servidores.
RUN for a in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -trimpath -ldflags="-s -w" -o /out/usr/local/lib/hub-backup/hub-backup-linux-$a ./cmd/hub-backup || exit 1; \
    done && \
    mkdir -p /out/usr/local/bin && ln -s ../lib/hub-backup/hub-backup-linux-$TARGETARCH /out/usr/local/bin/hub-backup && \
    mkdir -m 700 /out/data

FROM docker:29.9.3-cli AS docker

# Daqui em diante, só cópias: nada precisa rodar na arquitetura do destino.
FROM alpine:3.24
LABEL org.opencontainers.image.licenses="MIT"
COPY LICENSE /usr/share/licenses/hub-backup/LICENSE
COPY --from=docker /usr/local/bin/docker /usr/local/bin/docker
COPY --from=build /out/ /
ENV BACKUP_DATA=/data BACKUP_AGENTS_DIR=/usr/local/lib/hub-backup
VOLUME /data
EXPOSE 8080
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["hub-backup"]
CMD ["serve"]
