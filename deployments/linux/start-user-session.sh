#!/usr/bin/env bash
# XDG autostart supplies fresh display credentials on every desktop login.
set -euo pipefail
[[ -n ${DISPLAY:-} || -n ${WAYLAND_DISPLAY:-} ]] || exit 0
config_home=${XDG_CONFIG_HOME:-$HOME/.config}
if [[ -f $config_home/systemd/user/sshvnc.service ]] && grep -q 'JumpVNC' "$config_home/systemd/user/sshvnc.service"; then
    systemctl --user disable --now sshvnc.service
fi
systemctl --user daemon-reload
for var in DISPLAY XAUTHORITY WAYLAND_DISPLAY XDG_SESSION_TYPE XDG_CURRENT_DESKTOP; do
    if [[ -n ${!var:-} ]]; then
        systemctl --user import-environment "$var"
    else
        systemctl --user unset-environment "$var"
    fi
done
# Never unset session runtime/D-Bus vars owned by systemd/PAM; only import if present.
for var in XDG_RUNTIME_DIR DBUS_SESSION_BUS_ADDRESS; do
    if [[ -n ${!var:-} ]]; then
        systemctl --user import-environment "$var"
    fi
done
systemctl --user restart jumpvnc.service
