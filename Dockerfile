FROM docker.io/library/node:24-bookworm-slim AS console
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM docker.io/library/golang:1.26.9-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
ARG GOPROXY=https://proxy.golang.org,direct
RUN go mod download
COPY internal/ internal/
COPY --from=console /src/internal/server/web/dist/ internal/server/web/dist/
COPY cmd/acmux/ cmd/acmux/
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/acmux ./cmd/acmux

FROM antonhub/debian-baseimage:latest
COPY --from=build /out/acmux /app/acmux
COPY rootfs/etc/cont-init.d/ /etc/cont-init.d/
COPY rootfs/etc/service/ /etc/runit/runsvdir/default/
HEALTHCHECK --interval=30s --timeout=5s --retries=3 CMD curl -fsS http://127.0.0.1:8080/healthz || exit 1
