#!/usr/bin/env bash
# 在 Proxmox VE (PVE) 宿主机上安全创建一台独立的 Lunaris 云端沙箱虚拟机（Debian 13 Cloud-Init）。
# 安全约束：绝不修改 OpenWrt、PVE 网络桥接、GPU 直通配置或任何已有虚拟机，仅新增一台独立沙箱 VM。
#
# 用法（在 PVE 宿主机以 root 运行）：
#   SANDBOX_TOKEN='<管理后台生成的沙箱节点令牌>' \
#   WG_VPS_ENDPOINT='<VPS公网IP>:51820' \
#   WG_VPS_PUBKEY='<VPS wg-lunaris 公钥>' \
#   bash pve-create-sandbox-vm.sh
set -euo pipefail

VMID="${VMID:-$(pvesh get /cluster/nextid)}"
VM_NAME="${VM_NAME:-lunaris-sandbox}"
STORAGE="${STORAGE:-local-lvm}"
BRIDGE="${BRIDGE:-vmbr0}"
CORES="${CORES:-4}"
MEMORY="${MEMORY:-6144}"
DISK_GB="${DISK_GB:-40}"
SSH_PUBKEY_PATH="${SSH_PUBKEY_PATH:-/root/.ssh/authorized_keys}"
IMG_DIR="/var/lib/vz/template/cache"
IMG_FILE="$IMG_DIR/debian-13-genericcloud-amd64.qcow2"
IMG_URL="https://cloud.debian.org/images/cloud/trixie/latest/debian-13-genericcloud-amd64.qcow2"

echo ">>> [1/5] Preparing Debian 13 cloud image (VMID=$VMID, name=$VM_NAME, ${CORES}C/${MEMORY}MB/${DISK_GB}G on $STORAGE)"
mkdir -p "$IMG_DIR"
if [ ! -f "$IMG_FILE" ]; then
  curl -fL "$IMG_URL" -o "$IMG_FILE"
fi

echo ">>> [2/5] Creating isolated VM $VMID ($VM_NAME) on bridge $BRIDGE"
qm create "$VMID" \
  --name "$VM_NAME" \
  --memory "$MEMORY" \
  --cores "$CORES" \
  --cpu host \
  --net0 "virtio,bridge=$BRIDGE" \
  --ostype l26 \
  --agent enabled=1

qm importdisk "$VMID" "$IMG_FILE" "$STORAGE"
qm set "$VMID" \
  --scsihw virtio-scsi-pci \
  --scsi0 "${STORAGE}:vm-${VMID}-disk-0,discard=on" \
  --ide2 "${STORAGE}:cloudinit" \
  --boot c --bootdisk scsi0 \
  --serial0 socket --vga serial0 \
  --ipconfig0 ip=dhcp \
  --ciuser root

if [ -f "$SSH_PUBKEY_PATH" ]; then
  qm set "$VMID" --sshkeys "$SSH_PUBKEY_PATH"
fi

qm resize "$VMID" scsi0 "${DISK_GB}G"

echo ">>> [3/5] Starting VM $VMID and waiting for DHCP IP via qemu-guest-agent / ARP"
qm start "$VMID"

echo ">>> [4/5] VM $VMID ($VM_NAME) booted!"
echo "    1. Query VM IP: qm guest cmd $VMID network-get-interfaces"
echo "    2. Inside VM, configure WireGuard (10.77.0.2/24 -> \$WG_VPS_ENDPOINT) and run:"
echo "       bash infra/sandbox/quick-install.sh \"\$SANDBOX_TOKEN\" 10.77.0.2:7070"
echo "    3. Verify node health in Lunaris Admin Console -> 系统/代码沙箱."
