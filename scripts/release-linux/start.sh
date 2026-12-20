#!/usr/bin/env bash
set -eu
cd -- "$(dirname -- "$0")"
bin="$(pwd -P)/dst-admin-go"
pidfile=.dst-admin-go.pid
running() {
    [[ -f "$pidfile" ]] && read -r pid < "$pidfile" &&
    [[ "$pid" =~ ^[1-9][0-9]*$ && "/proc/$pid/exe" -ef "$bin" && "/proc/$pid/cwd" -ef . ]]
}
start_panel() {
    if running; then echo "面板已在运行，PID $pid"; return; fi
    [[ -x "$bin" ]] || { echo "请先执行 chmod +x dst-admin-go"; exit 1; }
    nohup "$bin" >>log.log 2>&1 </dev/null 9>&- &
    echo "$!" > "$pidfile"
    sleep 1
    running || { echo "启动失败，请查看 log.log"; exit 1; }
    echo "面板进程已启动，PID $pid"
}
stop_panel() {
    if ! running; then echo "未找到本脚本管理的面板进程"; return; fi
    kill -TERM "$pid"
    for ((i=0;i<20;i++)); do
        if ! running; then rm -f -- "$pidfile"; echo "面板已停止"; return; fi
        sleep 1
    done
    echo "面板尚未退出，请检查 log.log"
    exit 1
}
action="${1:-}"
if [[ -z "$action" ]]; then read -rp '1.启动  2.关闭  3.重启  请选择操作 ' action; fi
exec 9>.dst-admin-go.lock
flock -n 9 || { echo "已有操作进行中，请稍后再试"; exit 1; }
case "$action" in
    1|start) start_panel ;;
    2|stop) stop_panel ;;
    3|restart) stop_panel; start_panel ;;
    *) echo "用法 bash start.sh [start|stop|restart]"; exit 1 ;;
esac
