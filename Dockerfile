ARG GO_IMAGE=golang:1.26.2-alpine
ARG NODE_IMAGE=node:22-alpine
ARG DOCKER_CLI_IMAGE=docker:28-cli
ARG API_RUNTIME_IMAGE=alpine:3.21

# 每次 API 构建直接从共享源生成目录，不依赖前端先构建或手工复制。
FROM ${NODE_IMAGE} AS terrain-catalog
WORKDIR /workspace
COPY senspace-web/scripts/build/sync-terrain-plant-catalog.mjs senspace-web/scripts/build/sync-terrain-plant-catalog.mjs
COPY senspace-web/src/components/StarSky/terrain/domain/schema/TerrainPlantCatalog.data.json senspace-web/src/components/StarSky/terrain/domain/schema/TerrainPlantCatalog.data.json
COPY senspace/go.mod senspace/go.mod
RUN node senspace-web/scripts/build/sync-terrain-plant-catalog.mjs --require-backend \
    && node senspace-web/scripts/build/sync-terrain-plant-catalog.mjs --check --require-backend

FROM ${GO_IMAGE} AS builder

ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY}

WORKDIR /src

COPY senspace/go.mod senspace/go.sum ./
RUN go mod download

COPY senspace/ .
COPY --from=terrain-catalog /workspace/senspace/service/planet/terrain/plant_catalog.json service/planet/terrain/plant_catalog.json
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /out/senspace main.go \
    && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /out/publish-official-continent ./cmd/publish_official_continent

FROM ${DOCKER_CLI_IMAGE} AS dockercli

# 编译轻量原生 gltfpack（~400KB）并裁剪提取 KTX-Software CLI（~5.7MB），支撑动态资产三档 LOD 自动减面与 KTX2 转码。
FROM ${API_RUNTIME_IMAGE} AS terrain-tools
ARG MESHOPT_VERSION=0.22
ARG KTX_VERSION=4.4.2
RUN apk add --no-cache curl g++ tar bzip2 binutils \
    && mkdir -p /opt/terrain-tools/bin /opt/terrain-tools/lib /tmp/tools \
    && curl -fsSL "https://github.com/zeux/meshoptimizer/archive/refs/tags/v${MESHOPT_VERSION}.tar.gz" -o /tmp/tools/meshopt.tar.gz \
    && tar -xzf /tmp/tools/meshopt.tar.gz -C /tmp/tools \
    && g++ -O2 -std=c++11 -I"/tmp/tools/meshoptimizer-${MESHOPT_VERSION}/src" -I"/tmp/tools/meshoptimizer-${MESHOPT_VERSION}/gltf" \
       /tmp/tools/meshoptimizer-${MESHOPT_VERSION}/src/*.cpp /tmp/tools/meshoptimizer-${MESHOPT_VERSION}/gltf/*.cpp \
       -lm -o /opt/terrain-tools/bin/gltfpack \
    && strip /opt/terrain-tools/bin/gltfpack \
    && curl -fsSL "https://github.com/KhronosGroup/KTX-Software/releases/download/v${KTX_VERSION}/KTX-Software-${KTX_VERSION}-Linux-x86_64.tar.bz2" -o /tmp/tools/ktx.tar.bz2 \
    && tar -xjf /tmp/tools/ktx.tar.bz2 -C /tmp/tools \
    && cp "/tmp/tools/KTX-Software-${KTX_VERSION}-Linux-x86_64/bin/ktx" /opt/terrain-tools/bin/ktx \
    && cp -a /tmp/tools/KTX-Software-${KTX_VERSION}-Linux-x86_64/lib/libktx.so* /opt/terrain-tools/lib/ \
    && rm -rf /tmp/tools

FROM ${API_RUNTIME_IMAGE}

RUN apk add --no-cache ca-certificates tzdata libstdc++ gcompat

WORKDIR /app

COPY --from=builder /out/senspace /app/senspace
COPY --from=builder /out/publish-official-continent /app/publish-official-continent
COPY --from=builder /src/asset /app/asset
COPY --from=dockercli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=terrain-tools /opt/terrain-tools /opt/terrain-tools

ENV PATH="/opt/terrain-tools/bin:${PATH}"
ENV SENSPACE_ENV=uat

EXPOSE 9010

CMD ["/app/senspace"]
