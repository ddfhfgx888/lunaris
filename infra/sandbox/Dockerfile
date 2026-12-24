# 沙箱镜像：构建后在每台沙箱 VM 上执行  docker build -t lunaris-sandbox:latest infra/sandbox
FROM debian:13-slim

# 打包 / 解包工具：zip unzip（Debian zip 包）、tar gzip（基础系统自带）、xz bzip2、7z（7zip 包）；python3 自带 zipfile。
# sandbox_export_file 导出目录时用 python3 zipfile 打包，不依赖 zip 命令；这些命令供模型自行打包 / 解包时使用。
RUN apt-get update && apt-get install -y --no-install-recommends \
      python3 python3-pip python3-venv nodejs npm git curl ca-certificates jq unzip zip \
      tar gzip xz-utils bzip2 7zip file \
      build-essential fonts-noto-cjk \
    && rm -rf /var/lib/apt/lists/* \
    && zip -v >/dev/null && unzip -v >/dev/null && 7z i >/dev/null && python3 -c 'import zipfile, tarfile'

# 常用文档 / 数据处理工具（沙箱允许出网，缺什么模型也可以 pip install；预装是为了省时间、少失败）。
# 核心包（Debian 13 里确有的名称；docx / pptx / xlsxwriter / tabulate 没有 apt 包，改由下面的 pip 必装步骤提供）：任何一个装不上都让构建失败。
RUN apt-get update && apt-get install -y --no-install-recommends \
      python3-openpyxl python3-reportlab python3-pypdf \
      python3-pandas python3-numpy python3-scipy python3-matplotlib python3-pil \
      python3-requests python3-bs4 python3-lxml python3-yaml python3-markdown python3-jinja2 \
      pandoc poppler-utils sqlite3 fonts-liberation fonts-dejavu-core \
    && rm -rf /var/lib/apt/lists/* \
    && python3 -c 'import openpyxl, reportlab, pypdf, pandas, numpy, matplotlib, PIL, requests, bs4, lxml' \
    && pandoc --version >/dev/null

# 可选包：LibreOffice（headless，用于 docx/xlsx/pptx 转 PDF 与预览）逐个尝试，失败只告警不中断。
RUN apt-get update \
    && for p in libreoffice-writer libreoffice-calc libreoffice-impress python3-seaborn ripgrep imagemagick ghostscript graphviz fonts-noto-color-emoji fonts-wqy-microhei; do \
         apt-get install -y --no-install-recommends "$p" || echo "WARN: 可选包 $p 未能安装"; \
       done \
    && rm -rf /var/lib/apt/lists/*

# Debian 13 的 pip 受 PEP 668 限制，镜像里统一放开（容器本身就是一次性环境）。
ENV PIP_BREAK_SYSTEM_PACKAGES=1 PIP_DISABLE_PIP_VERSION_CHECK=1 PIP_NO_CACHE_DIR=1
# 必装 pip 包：失败即构建失败（Debian 13 没有对应 apt 包）。
RUN pip install python-docx python-pptx XlsxWriter tabulate \
    && python3 -c 'import docx, pptx, xlsxwriter, tabulate'

# 其余只在 pip 里才有的库：逐个尝试，失败只告警。
RUN for p in pdfplumber fpdf2 pymupdf; do \
      pip install "$p" || echo "WARN: pip 包 $p 未能安装"; \
    done

# Node：npm 全局目录放到用户目录，sandbox 用户不用 root 也能 npm install -g
ENV NPM_CONFIG_PREFIX=/home/sandbox/.npm-global PATH=/home/sandbox/.npm-global/bin:/home/sandbox/.local/bin:$PATH
# matplotlib 中文字体与无界面后端
ENV MPLBACKEND=Agg

# 工作区目录归 uid 1000 所有：Docker 首次挂载新的命名卷时会继承这里的属主
RUN useradd -m -u 1000 -s /bin/bash sandbox \
    && mkdir -p /workspace && chown 1000:1000 /workspace

USER 1000:1000
WORKDIR /workspace
CMD ["sleep", "infinity"]
