#!/bin/zsh

set -euo pipefail

label="com.kemi.ipv6-flow-transfer"
launch_agents_dir="/Users/kemi/Library/LaunchAgents"
installed_plist="${launch_agents_dir}/${label}.plist"
launch_domain="gui/$(id -u)"

if [[ "$(id -un)" != "kemi" ]]; then
	print -u2 "请使用 kemi 用户运行此脚本，不要使用 sudo。"
	exit 1
fi

print "停止并卸载 ${label}"
launchctl bootout "${launch_domain}/${label}" 2>/dev/null || true

if [[ -f "${installed_plist}" ]]; then
	rm -f "${installed_plist}"
	print "已删除 ${installed_plist}"
else
	print "未找到已安装的 plist，跳过删除"
fi

print "服务已卸载。项目源码、编译文件和日志未删除。"
