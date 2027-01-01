# Lunaris 一体化镜像：后端 + 内置网页。配合 deploy/docker/docker-compose.yml 使用，见 docs/SETUP.md。
FROM node:22-bookworm-slim AS web
WORKDIR /src
COPY package.json package-lock.json ./
COPY packages/ui/package.json packages/ui/
COPY web/package.json web/
RUN npm ci --no-audit --no-fund
COPY packages packages
COPY web web
COPY cli/ cli/
RUN npm run build:web

FROM golang:1.27-bookworm AS server
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server ./
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/lunaris-backend ./cmd/backend \
    && CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/lunaris-worker ./cmd/worker

FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata curl \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 10001 --home /data --shell /usr/sbin/nologin lunaris \
    && install -d -o lunaris -g lunaris -m 0700 /data
COPY --from=server /out/lunaris-backend /usr/local/bin/lunaris-backend
COPY --from=server /out/lunaris-worker /usr/local/bin/lunaris-worker
COPY --from=web /src/web/dist /usr/share/lunaris/web
ENV LUNARIS_ADDR=0.0.0.0:8080 \
    LUNARIS_WEB_DIR=/usr/share/lunaris/web \
    LUNARIS_CONFIG_FILE=/data/config.json \
    LUNARIS_TRUSTED_PROXIES=subnet
USER lunaris
WORKDIR /data
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["lunaris-backend"]
