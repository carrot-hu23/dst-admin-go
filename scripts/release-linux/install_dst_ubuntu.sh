#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")"
steam="$HOME/steamcmd"
game="$HOME/dst-dedicated-server"
data="$HOME/.klei/DoNotStarveTogether"
if [[ -e "$steam/steamcmd.sh" || -e "$game" || -e dst_config.bak ]]; then
    echo "检测到已有安装或配置备份，请直接配置 dst_config，避免重复安装。"
    exit 1
fi
admin=()
if (( EUID != 0 )); then admin=(sudo); fi
"${admin[@]}" dpkg --add-architecture i386
"${admin[@]}" apt-get update
"${admin[@]}" apt-get install -y libc6:i386 libgcc-s1:i386 libstdc++6:i386 libstdc++6 libcurl4-gnutls-dev:i386 wget ca-certificates screen procps util-linux
mkdir -p "$steam" "$data/MyDediServer" "$data/backup" "$data/download_mod"
archive=$(mktemp)
trap 'rm -f -- "$archive"' EXIT
wget -O "$archive" https://steamcdn-a.akamaihd.net/client/installer/steamcmd_linux.tar.gz
tar -xzf "$archive" -C "$steam"
(cd "$steam" && ./steamcmd.sh +force_install_dir "$game" +login anonymous +app_update 343050 validate +quit)
[[ -f "$game/bin64/dontstarve_dedicated_server_nullrenderer_x64" ]] || { echo "未找到 64 位服务器程序，请检查 SteamCMD 输出"; exit 1; }
if [[ -f dst_config ]]; then cp -p -- dst_config dst_config.bak; fi
cat > dst_config <<EOF
steamcmd=$steam
force_install_dir=$game
donot_starve_server_directory=
persistent_storage_root=
cluster=MyDediServer
backup=$data/backup
mod_download_path=$data/download_mod
bin=64
beta=0
EOF
echo "安装完成，请核对 dst_config。"
