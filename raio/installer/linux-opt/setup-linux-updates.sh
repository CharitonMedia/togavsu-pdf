#!/usr/bin/env bash
# One-time setup of background RaioPDF updates for an /opt/raiopdf install.
# Run as root from a checkout or a copy of installer/linux-opt:
#
#   sudo bash setup-linux-updates.sh
#
# Installs the updater into /usr/local/lib/raiopdf-updater, enables a daily
# systemd timer, and runs one update right away.
set -Eeuo pipefail
[[ $(id -u) -eq 0 ]] || { echo "run with sudo" >&2; exit 1; }
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
for tool in python3 openssl bsdtar curl systemctl; do
  command -v "$tool" >/dev/null || { echo "missing $tool" >&2; exit 1; }
done
[[ -s $here/updater.pub ]] || { echo "missing $here/updater.pub" >&2; exit 1; }

lib=/usr/local/lib/raiopdf-updater
install -d -m755 "$lib"
install -m755 "$here/raiopdf-update" "$here/install-raiopdf-opt.sh" "$lib/"
install -m644 "$here/updater.pub" "$lib/updater.pub"
install -m644 "$here/raiopdf-update.service" "$here/raiopdf-update.timer" /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now raiopdf-update.timer
systemctl start raiopdf-update.service || true
journalctl -u raiopdf-update.service -n 20 --no-pager -o cat
