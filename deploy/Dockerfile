FROM oven/bun:1.4.4@sha256:1d22548f177f4ff38e0c15baa3c2c46c6c2060ba2d1bc573bb4720b407548f1d AS frontend
WORKDIR /build/gateway/web
COPY gateway/web/package.json gateway/web/bun.lock ./
RUN bun install --frozen-lockfile
COPY gateway/web/ ./
COPY gateway/VERSION /build/gateway/VERSION
RUN VITE_REACT_APP_VERSION="$(cat /build/gateway/VERSION)" bun run build

FROM golang:1.26.11-bookworm@sha256:dc40a13b61304647ed7e5d581d246b86413dfc29d63c6d018310feb93cd98fc0 AS backend
ENV CGO_ENABLED=0 GOWORK=off GOEXPERIMENT=greenteagc
ARG TARGETOS
ARG TARGETARCH
ARG GOPROXY=https://proxy.golang.org,direct
ARG GO_BUILD_PARALLELISM=4
ENV GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} GOPROXY=${GOPROXY}
WORKDIR /build/gateway
COPY gateway/go.mod gateway/go.sum ./
COPY gateway/relaykit/go.mod ./relaykit/go.mod
COPY gateway/tokenkit/go.mod ./tokenkit/go.mod
# Preserve relative replace targets without requiring a workspace-level go.work.
COPY extensions/ /build/extensions/
RUN --mount=type=cache,id=newapi-go-modules,target=/go/pkg/mod go mod download -x
COPY gateway/ ./
COPY --from=frontend /build/gateway/web/dist ./web/dist
RUN --mount=type=cache,id=newapi-go-modules,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -p "${GO_BUILD_PARALLELISM}" -pgo="$(go list -m -f '{{.Dir}}' github.com/MoeForge/moejs)/default.pgo" \
    -ldflags "-s -w -X github.com/QuantumNous/new-api/common.Version=$(cat VERSION)" \
    -o /build/new-api .

FROM debian:bookworm-slim@sha256:f06537653ac770703bc45b4b113475bd402f451e85223f0f2837acbf89ab020a
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata libasan8 wget \
    && rm -rf /var/lib/apt/lists/* \
    && update-ca-certificates
COPY --from=backend /build/new-api /new-api
COPY gateway/LICENSE gateway/NOTICE gateway/THIRD-PARTY-LICENSES.md /licenses/
WORKDIR /data
EXPOSE 3000
ENTRYPOINT ["/new-api"]
