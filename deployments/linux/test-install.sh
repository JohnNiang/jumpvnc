#!/usr/bin/env bash
# Acceptance on a disposable Linux build runner; never run on a production host.
set -euo pipefail
umask 077
package=$(realpath "${1:?pass the extracted Linux server package}")
account=svnc-ci
home=$(getent passwd "$account" | cut -d: -f6)
state=/var/lib/jumpvnc/$account
sudoers=/etc/sudoers.d/jumpvnc-installer-ci
trap 'rm -f "$sudoers"' EXIT
printf '%s ALL=(root) NOPASSWD: ALL\n' "$account" > "$sudoers"
chmod 440 "$sudoers"
# Install the exact tar contents, using the real Go initializer and ELF backend.
runuser -u "$account" -- bash "$package/install.sh" --no-start > /tmp/jumpvnc-install-output
for file in config.yaml ssh_host_ed25519_key connection-password.txt; do
    test "$(stat -c %a "$state/$file")" = 600
    test "$(stat -c %U "$state/$file")" = "$account"
done
test -f "$home/.config/autostart/jumpvnc.desktop"
test -f "$home/.config/systemd/user/jumpvnc.service"
test -x /opt/jumpvnc/bin/jumpvnc-session
backend=/opt/jumpvnc/backends/linux
cmp "$package/backends/linux/svnc-wayland.so" "$backend/svnc-wayland.so"
if readelf -d "$backend/svnc-desktop" | grep -E 'NEEDED.*\[lib(wayland-client|xkbcommon|pipewire-0\.3|systemd)\.so'; then
    echo 'The X11 executable directly depends on Wayland module libraries' >&2
    exit 1
fi
# A nonexistent socket must fail inside the installed module, after resolving its RFB symbols.
probe=$(mktemp)
printf 'probe\n' > "$probe"
chown "$account" "$probe"
runuser -u "$account" -- env -u WAYLAND_SOCKET WAYLAND_DISPLAY=/dev/null SVNC_WAYLAND_BACKEND=direct \
    "$backend/svnc-desktop" --listen 127.0.0.1:5900 --password-file "$probe" > /tmp/jumpvnc-wayland-probe 2>&1 || test "$?" = 2
rm -f "$probe"
grep -q 'Cannot connect to Wayland display' /tmp/jumpvnc-wayland-probe
# Upgrades preserve the host identity, connection password and configuration.
sha256sum "$state/config.yaml" "$state/ssh_host_ed25519_key" "$state/connection-password.txt" > /tmp/jumpvnc-install-before.sha256
runuser -u "$account" -- bash "$package/install.sh" --no-start > /tmp/jumpvnc-upgrade-output
cmp "$package/backends/linux/svnc-wayland.so" "$backend/svnc-wayland.so"
sha256sum -c /tmp/jumpvnc-install-before.sha256
# Simulate the old state directory and verify migration keeps all credentials.
install -d -m 755 /var/lib/sshvnc
mv "$state" "/var/lib/sshvnc/$account"
# An unreadable legacy directory must abort, never generate a new identity.
chmod 700 /var/lib/sshvnc
if runuser -u "$account" -- bash "$package/install.sh" --no-start > /tmp/jumpvnc-blocked-migrate-output 2>&1; then
    echo 'Installer ignored an unreadable legacy configuration' >&2
    exit 1
fi
test ! -f "$state/ssh_host_ed25519_key"
chmod 755 /var/lib/sshvnc
runuser -u "$account" -- bash "$package/install.sh" --no-start > /tmp/jumpvnc-migrate-output
sha256sum -c /tmp/jumpvnc-install-before.sha256
runuser -u "$account" -- bash /opt/jumpvnc/install.sh --info > /tmp/jumpvnc-info-output
grep -q 'connection-password.txt' /tmp/jumpvnc-info-output
if grep -q 'BEGIN OPENSSH PRIVATE KEY' /tmp/jumpvnc-info-output; then
    echo 'Connection information leaked a private key' >&2
    exit 1
fi
printf 'PASS: Linux package installation, private credentials, autostart, upgrade preservation and connection information\n'
