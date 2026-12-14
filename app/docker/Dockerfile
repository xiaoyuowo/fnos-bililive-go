# 构建上下文为 app/ 目录：
#   docker build -f app/docker/Dockerfile -t ghcr.io/xiaoyuowo/bililivego-fnos:0.0.1-dev app/
ARG GOLANG_IMAGE=golang:1.25-bookworm
ARG RUNTIME_IMAGE=debian:bookworm-slim
ARG BILILIVE_REPO=https://github.com/bililive-go/bililive-go.git
ARG BILILIVE_COMMIT=275fd45f42b123a621c694227f38992e71367ca2
# bgo 二进制自身的版本号必须是上游版本号：bgo 用它和自己的发布做比较来实现自更新。
# 应用包版本（APP_VERSION）只用于包、面板与镜像标签，不能注入这里。
ARG BILILIVE_VERSION=0.8.4
ARG APP_VERSION=0.0.1-dev
ARG GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct
ARG NODE_VERSION=20.10.0
# 国内构建可覆盖：apt 镜像站、Node 下载地址、npm 源
ARG APT_MIRROR=deb.debian.org
ARG NODE_DIST_URL=https://nodejs.org/dist
ARG NPM_REGISTRY=https://registry.npmjs.org

FROM ${GOLANG_IMAGE} AS builder

ARG BILILIVE_REPO
ARG BILILIVE_COMMIT
ARG BILILIVE_VERSION
ARG APP_VERSION
ARG GOPROXY
ARG NODE_VERSION
ARG APT_MIRROR
ARG NODE_DIST_URL
ARG NPM_REGISTRY

ENV DEBIAN_FRONTEND=noninteractive
ENV GOPROXY=$GOPROXY

RUN if [ "$APT_MIRROR" != "deb.debian.org" ]; then \
      for f in /etc/apt/sources.list /etc/apt/sources.list.d/*.sources; do \
        [ -f "$f" ] && sed -i "s|deb.debian.org|$APT_MIRROR|g" "$f"; \
      done; \
    fi; \
    apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl git xz-utils \
    && rm -rf /var/lib/apt/lists/*

# 上游 .node-version 在固定提交上要求 Node 20.10.0
RUN set -eux; \
    arch="$(dpkg --print-architecture)"; \
    case "$arch" in \
      amd64) node_arch=x64 ;; \
      arm64) node_arch=arm64 ;; \
      *) echo "unsupported build architecture: $arch" >&2; exit 1 ;; \
    esac; \
    curl -fsSLo /tmp/node.tar.xz "${NODE_DIST_URL}/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-${node_arch}.tar.xz"; \
    tar -xJf /tmp/node.tar.xz -C /usr/local --strip-components=1; \
    rm -f /tmp/node.tar.xz; \
    npm install --global yarn@1.22.22 --registry="${NPM_REGISTRY}"; \
    yarn config set registry "${NPM_REGISTRY}" >/dev/null; \
    node --version; yarn --version

RUN set -eux; \
    git init /build/src; \
    cd /build/src; \
    git remote add origin "$BILILIVE_REPO"; \
    git fetch --depth 1 origin "$BILILIVE_COMMIT" || git fetch origin "$BILILIVE_COMMIT"; \
    git checkout --detach FETCH_HEAD; \
    test "$(git rev-parse HEAD)" = "$BILILIVE_COMMIT"

# release 构建会内嵌 src/webapp/build，因此先构建前端
RUN set -eux; \
    cd /build/src; \
    yarn --cwd src/webapp install --frozen-lockfile; \
    yarn --cwd src/webapp build; \
    go run build.go release \
      --version "$BILILIVE_VERSION" \
      --platform linux \
      --arch "$(go env GOARCH)" \
      --no-telemetry; \
    test -x "bin/bililive-linux-$(go env GOARCH)"

# 面板后端 paneld：只依赖标准库，单独构建
COPY paneld/ /build/paneld/
RUN set -eux; \
    cd /build/paneld; \
    CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o /build/paneld-bin .

FROM ${RUNTIME_IMAGE}

ARG APT_MIRROR
ARG APP_VERSION
ARG BILILIVE_COMMIT
ARG BILILIVE_VERSION

LABEL org.opencontainers.image.title="bililive-go (fnOS)" \
      org.opencontainers.image.description="bililive-go 单容器镜像，供 fnOS 统一网关与独立端口使用" \
      org.opencontainers.image.version="$APP_VERSION" \
      org.opencontainers.image.revision="$BILILIVE_COMMIT" \
      org.opencontainers.image.source="https://github.com/bililive-go/bililive-go"

ENV DEBIAN_FRONTEND=noninteractive \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    HOME=/appdata

# 上游启动 bililive-tools 时只传 PATH、不传 HOME；容器内的包用户没有 passwd 条目时，
# libuv 的 uv_os_homedir 会直接 ENOENT，导致工具进程反复崩溃重启，因此补上固定条目。
RUN if [ "$APT_MIRROR" != "deb.debian.org" ]; then \
      for f in /etc/apt/sources.list /etc/apt/sources.list.d/*.sources; do \
        [ -f "$f" ] && sed -i "s|deb.debian.org|$APT_MIRROR|g" "$f"; \
      done; \
    fi; \
    apt-get update \
    && apt-get install -y --no-install-recommends \
        nginx \
        curl \
        ca-certificates \
        tzdata \
        iproute2 \
        ffmpeg \
        apache2-utils \
        libcap2-bin \
        libatomic1 \
        bash \
    && rm -rf /var/lib/apt/lists/* \
    && rm -f /etc/nginx/sites-enabled/default /etc/nginx/conf.d/default.conf \
    && mkdir -p /usr/share/bililive-go /opt/bililive/tools /opt/bililive/tmp_for_exec \
                /srv/bililive /srv/panel /etc/bililive-go /appdata /fnos \
    && setcap cap_net_admin+ep "$(command -v tc)" \
    && printf 'bililive-go:x:999:991:Bililive-Go:/appdata:/bin/sh\n' >> /etc/passwd \
    && printf 'bililive-go:x:991:\n' >> /etc/group

COPY --from=builder /build/paneld-bin /usr/local/bin/paneld
COPY --from=builder /build/src/bin/bililive-linux-* /usr/local/bin/bililive-go
COPY --from=builder /build/src/LICENSE /usr/share/doc/bililive-go/LICENSE
COPY docker/config.yml /usr/share/bililive-go/config.yml
COPY docker/nginx.conf /etc/nginx/nginx.conf
COPY docker/entrypoint.sh /usr/local/bin/entrypoint.sh
COPY docker/tc-domain-limit.sh /usr/local/bin/tc-domain-limit.sh

RUN chmod 0755 /usr/local/bin/bililive-go /usr/local/bin/paneld /usr/local/bin/entrypoint.sh /usr/local/bin/tc-domain-limit.sh \
    && chmod 0644 /usr/share/bililive-go/config.yml /etc/nginx/nginx.conf

# 记录镜像内 bgo 的版本：entrypoint 用它判断包内版本是否已经比用户自更新的版本新，
# 避免应用升级后反而启动 appdata 里更旧的二进制。
RUN printf '%s\n' "$BILILIVE_VERSION" > /usr/share/bililive-go/bgo-version \
    && chmod 0644 /usr/share/bililive-go/bgo-version

WORKDIR /appdata

EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
