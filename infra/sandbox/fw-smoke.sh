#!/usr/bin/env bash
# 出网冒烟（节点上 root 运行）：公网应通；内网 / 元数据 / 宿主 / WireGuard / 邮件端口应不通；pip 与 docx 应可用。
IMG=${1:-lunaris-sandbox:latest}; NET=${2:-lunaris-egress}
# 与 agent 用同一组解析器
ENV_FILE=${LUNARIS_ETC_DIR:-/etc/lunaris}/sandbox-agent.env
DNS=$(sed -n 's/^LUNARIS_SANDBOX_DNS=//p' "$ENV_FILE" 2>/dev/null | tail -n 1); DNS=${DNS:-1.1.1.1,8.8.8.8}
DNS_ARGS=(); for ip in ${DNS//,/ }; do DNS_ARGS+=(--dns "$ip"); done
grep -qs '^LUNARIS_SANDBOX_DNS_TCP=1$' "$ENV_FILE" && DNS_ARGS+=(--dns-option use-vc)
ROUTER=$(ip -4 route show default | awk '{print $3; exit}')        # 局域网路由器
NODE=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')   # 本节点的局域网地址
run() { docker run --rm --network "$NET" "${DNS_ARGS[@]}" --cap-drop ALL -u 1000:1000 "$IMG" sh -c "$1"; }
t() { local name=$1 want=$2 cmd=$3; if run "$cmd" >/tmp/fw-smoke.out 2>&1; then got=reach; else got=blocked; fi
      [ "$got" = "$want" ] && echo "PASS $name ($got)" || { echo "FAIL $name (want $want, got $got)"; FAIL=1; }; }
FAIL=0
t "公网 HTTPS"          reach   "curl -sS -m 10 -o /dev/null https://pypi.org/simple/"
t "域名解析"            reach   "getent hosts pypi.org"
t "本节点 $NODE:22"      blocked "python3 -c \"import socket;socket.create_connection(('$NODE',22),4)\""
t "本节点 agent $NODE:7070" blocked "curl -sS -m 4 -o /dev/null http://$NODE:7070/"
t "网关/宿主 10.99.0.1"  blocked "curl -sS -m 4 -o /dev/null http://10.99.0.1:7070/"
t "局域网路由器 $ROUTER" blocked "curl -sS -m 4 -o /dev/null http://$ROUTER/"
t "元数据 169.254.169.254" blocked "curl -sS -m 4 -o /dev/null http://169.254.169.254/"
t "SMTP 25"             blocked "python3 -c \"import socket;s=socket.create_connection(('smtp.gmail.com',25),5)\""
t "pip install"         reach   "pip install --user --quiet requests-toolbelt && python3 -c 'import requests_toolbelt'"
t "python-docx 生成"    reach   "cd /tmp && python3 -c \"import docx; d=docx.Document(); d.add_heading('测试',1); d.add_paragraph('你好'); d.save('t.docx')\" && test -s t.docx"
t "LibreOffice 转 PDF"  reach   "cd /tmp && python3 -c \"import docx; d=docx.Document(); d.add_paragraph('你好 hello'); d.save('t.docx')\" && soffice --headless --convert-to pdf t.docx >/dev/null 2>&1 && test -s t.pdf"
[ "$FAIL" = 0 ] && echo "SMOKE: ALL PASS" || echo "SMOKE: FAILED"
exit $FAIL
