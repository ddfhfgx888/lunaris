# 带 Pi（编码代理，MIT）的沙箱镜像：在基础沙箱镜像上加固定版本的 Node 与 Pi。未在本机构建验证（见 docs/pi-desktop-integration.md §10）。
# Pi 1.5.0 的入口是 dist/bundle/cli.js（package.json 的 bin，已用真实 Pi 核实）；/usr/local/bin/pi 是调用它的小脚本。
#
# 构建（在沙箱节点上，先构建基础镜像 lunaris-sandbox:latest）：
#   1) 第一次：在任意联网机器上生成锁文件并提交（锁定全部传递依赖及其 sha512 integrity）：
#        cd infra/sandbox/pi && npm install --package-lock-only --ignore-scripts
#   2) 取官方 Node 发布包的 SHA-256（https://nodejs.org/dist/v<版本>/SHASUMS256.txt，核对其 GPG 签名），
#      以及 Pi 的 npm 发布包的 SHA-256（npm pack @earendil-works/pi-coding-agent@<版本> 后 sha256sum）；
#   3) docker build -f infra/sandbox/pi/Dockerfile \
#        --build-arg NODE_VERSION=22.19.0 --build-arg NODE_SHA256=<上一步的值> \
#        --build-arg PI_VERSION=1.5.0 --build-arg PI_TGZ_SHA256=<上一步的值> \
#        -t lunaris-sandbox:pi infra/sandbox/pi
#   4) 平台设置 sandbox.image = "lunaris-sandbox:pi"，再把 code_engine_pi 设为 {"cloud": true}。
# 校验值缺失或不符时构建直接失败；不使用 curl | sh 安装器，也不使用 latest。

ARG BASE_IMAGE=lunaris-sandbox:latest
FROM ${BASE_IMAGE}

ARG NODE_VERSION
ARG NODE_SHA256
ARG PI_VERSION
ARG PI_TGZ_SHA256

USER 0:0
RUN test -n "$NODE_VERSION" && test -n "$NODE_SHA256" && test -n "$PI_VERSION" && test -n "$PI_TGZ_SHA256" \
    || (echo "必须提供 NODE_VERSION / NODE_SHA256 / PI_VERSION / PI_TGZ_SHA256" >&2; exit 1)

# Node：官方二进制包，校验 SHA-256 后解压到 /opt/node（基础镜像里 Debian 的 nodejs 版本低于 Pi 要求的 22.19）
RUN set -eux; \
    curl -fsSLo /tmp/node.tar.xz "https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-x64.tar.xz"; \
    echo "${NODE_SHA256}  /tmp/node.tar.xz" | sha256sum -c -; \
    mkdir -p /opt/node && tar -xJf /tmp/node.tar.xz -C /opt/node --strip-components=1; \
    rm /tmp/node.tar.xz
ENV PATH=/opt/node/bin:$PATH

# Pi：按锁文件 npm ci（每个依赖都有 integrity 校验），Pi 本身的发布包再额外核对 SHA-256；禁用安装脚本
COPY package.json package-lock.json /opt/lunaris/pi/
RUN set -eux; \
    cd /opt/lunaris/pi; \
    npm pack "@earendil-works/pi-coding-agent@${PI_VERSION}" --silent >/dev/null; \
    echo "${PI_TGZ_SHA256}  earendil-works-pi-coding-agent-${PI_VERSION}.tgz" | sha256sum -c -; \
    rm -f ./*.tgz; \
    npm ci --ignore-scripts --omit=dev --no-audit --no-fund; \
    test -f /opt/lunaris/pi/node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js; \
    printf '#!/bin/sh\nexec node /opt/lunaris/pi/node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js "$@"\n' > /usr/local/bin/pi; \
    chmod 755 /usr/local/bin/pi; \
    pi --version
COPY lunaris-guard.ts command-safety.ts /opt/lunaris/pi/

USER 1000:1000
WORKDIR /workspace
