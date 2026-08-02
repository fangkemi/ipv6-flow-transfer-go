#!/bin/zsh

set -euo pipefail

project_dir="${0:A:h}"
label="com.kemi.ipv6-flow-transfer"
binary_path="${project_dir}/ipv6-flow-transfer"
source_plist="${project_dir}/launchd/${label}.plist"
launch_agents_dir="/Users/kemi/Library/LaunchAgents"
installed_plist="${launch_agents_dir}/${label}.plist"
log_dir="/Users/kemi/Library/Logs/ipv6-flow-transfer"
launch_domain="gui/$(id -u)"

if [[ "$(id -un)" != "kemi" ]]; then
	print -u2 "请使用 kemi 用户运行此脚本，不要使用 sudo。"
	exit 1
fi

print "[1/6] 编译并测试服务"
cd "${project_dir}"
go test ./...
go build -o "${binary_path}" .
chmod 755 "${binary_path}"

print "[2/6] 准备 LaunchAgent 目录"
mkdir -p "${launch_agents_dir}" "${log_dir}"

print "[3/6] 安装 plist"
cp "${source_plist}" "${installed_plist}"
plutil -lint "${installed_plist}"

print "[4/6] 停止旧服务（如果存在）"
launchctl bootout "${launch_domain}/${label}" 2>/dev/null || true

print "[5/6] 注册并启动服务"
launchctl bootstrap "${launch_domain}" "${installed_plist}"

print "[6/6] 检查运行状态"
launchctl print "${launch_domain}/${label}" | rg 'state =|pid =|path = ' || true
print "服务安装完成。日志目录：${log_dir}"
