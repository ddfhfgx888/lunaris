#!/usr/bin/env sh
# Lunaris Code CLI (OpenCode Engine) zero-sudo installer for macOS & Linux
set -eu

BASE_URL="${LUNARIS_DOWNLOAD_BASE:-https://www.lunariscloud.com/download/cli}"
INSTALL_DIR="${LUNARIS_INSTALL_DIR:-$HOME/.local/bin}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "$OS" in
  darwin) OS="darwin" ;;
  linux)  OS="linux" ;;
  *) echo "不支持的系统: $OS（Windows 请使用 install.ps1）" >&2; exit 1 ;;
esac

case "$ARCH" in
  x86_64|amd64)  ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "不支持的架构: $ARCH" >&2; exit 1 ;;
esac

BIN_NAME="lunaris-${OS}-${ARCH}"
URL="${BASE_URL}/${BIN_NAME}"

mkdir -p "$INSTALL_DIR"
TMP="${INSTALL_DIR}/.lunaris.tmp.$$"
echo "正在下载 Lunaris Code CLI (${OS}/${ARCH})..."
trap 'rm -f "$TMP" "$TMP.engine" "$TMP.tgz" "$TMP.sums"' EXIT
curl -fsSL "$BASE_URL/SHA256SUMS" -o "$TMP.sums"
verify() {
  want=$(awk -v name="$2" '$2==name {print $1}' "$TMP.sums")
  if command -v sha256sum >/dev/null; then actual=$(sha256sum "$1"); else actual=$(shasum -a 256 "$1"); fi
  [ "${actual%% *}" = "$want" ] || { echo "SHA256 校验失败: $2" >&2; exit 1; }
}
curl -fsSL "$URL" -o "$TMP"
verify "$TMP" "$BIN_NAME"
if [ "$BASE_URL" = "https://www.lunariscloud.com/download/cli" ]; then
  cpu=$ARCH
  if [ "$cpu" = amd64 ]; then cpu=x64; fi
  pkg="opencode-$OS-$cpu"
  curl -fsSL "https://registry.npmjs.org/$pkg/-/$pkg-1.19.6.tgz" -o "$TMP.tgz"
  tar -xzOf "$TMP.tgz" package/bin/opencode > "$TMP.engine"
else
  curl -fsSL "$BASE_URL/opencode-$OS-$ARCH" -o "$TMP.engine"
fi
verify "$TMP.engine" "opencode-$OS-$ARCH"
chmod +x "$TMP.engine"
mv -f "$TMP.engine" "$INSTALL_DIR/lunaris-opencode"
chmod +x "$TMP"
mv -f "$TMP" "${INSTALL_DIR}/lunaris"

if [ "$OS" = "darwin" ] && command -v xattr >/dev/null 2>&1; then
  xattr -d com.apple.quarantine "${INSTALL_DIR}/lunaris" 2>/dev/null || true
fi

# Ensure ~/.local/bin is on PATH without requiring sudo
add_path() {
  rc="$1"
  [ -n "$rc" ] || return 0
  if [ -f "$rc" ] && grep -q "$INSTALL_DIR" "$rc" 2>/dev/null; then
    return 0
  fi
  printf '\nexport PATH="%s:$PATH"\n' "$INSTALL_DIR" >> "$rc"
}

case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ;;
  *)
    if [ -n "${ZSH_VERSION:-}" ] || [ "${SHELL:-}" = "/bin/zsh" ]; then
      add_path "$HOME/.zshrc"
    else
      add_path "$HOME/.bashrc"
      add_path "$HOME/.profile"
    fi
    ;;
esac

echo ""
echo "✓ Lunaris Code CLI 已安装至 ${INSTALL_DIR}/lunaris（无需 sudo）"
"${INSTALL_DIR}/lunaris" --version || true
echo ""
echo "立即开始使用："
echo "  export PATH=\"${INSTALL_DIR}:\$PATH\""
echo "  lunaris"
