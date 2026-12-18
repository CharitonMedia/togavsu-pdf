#!/usr/bin/env bash
# Installs a RaioPDF .deb for all users under /opt/raiopdf on any glibc
# distribution (Arch and others without dpkg). Run as root:
#
#   install-raiopdf-opt.sh RaioPDF_<version>_amd64.deb [version]
#
# The new tree is unpacked next to the old one and swapped in with two renames,
# so a failed unpack never leaves a half-installed app. Settings live in each
# user's home and are not touched.
set -Eeuo pipefail

deb=${1:?usage: install-raiopdf-opt.sh PACKAGE.deb [version]}
version=${2:-}
root=${RAIOPDF_INSTALL_ROOT:-/opt/raiopdf}
[[ $(id -u) -eq 0 ]] || { echo "run as root" >&2; exit 1; }
[[ -f $deb ]] || { echo "no such package: $deb" >&2; exit 1; }

work=$(mktemp -d /var/tmp/raiopdf-install.XXXXXX)
staged="$root.new"
cleanup() { rm -rf -- "$work" "$staged"; }
trap cleanup EXIT

# A .deb is an ar archive holding data.tar.*; bsdtar reads both layers.
members=$(bsdtar -tf "$deb")
data=$(grep -m1 '^data\.tar' <<<"$members")
control=$(grep -m1 '^control\.tar' <<<"$members" || true)
bsdtar -xf "$deb" -C "$work" "$data"
mkdir -p "$work/tree"
bsdtar -xf "$work/$data" -C "$work/tree"
usr="$work/tree/usr"
[[ -x $usr/bin/raiopdf-shell ]] || { echo "package has no usr/bin/raiopdf-shell" >&2; exit 1; }

if [[ -z $version ]]; then
  bsdtar -xf "$deb" -C "$work" "$control"
  version=$(bsdtar -xOf "$work/$control" ./control 2>/dev/null | sed -n 's/^Version: //p' || true)
fi

rm -rf -- "$staged"
mkdir -p "$staged"
cp -a "$usr/bin" "$usr/lib" "$staged/"
printf '%s\n' "${version:-0.0.0}" > "$staged/VERSION"
chown -R root:root "$staged"
chmod 755 "$staged"

if [[ -d $root ]]; then
  rm -rf -- "$root.old"
  mv "$root" "$root.old"
fi
mv "$staged" "$root"
rm -rf -- "$root.old"

ln -sfn "$root/bin/raiopdf-shell" /usr/local/bin/raiopdf

# Icons: the package names them after its desktop entry's Icon=; install them as
# "raiopdf" so the entry below finds them.
icon_name=""
for desktop_src in "$usr"/share/applications/*.desktop; do
  [[ -f $desktop_src ]] && icon_name=$(sed -n 's/^Icon=//p' "$desktop_src")
  break
done
if [[ -n ${icon_name:-} && -d $usr/share/icons/hicolor ]]; then
  while IFS= read -r icon; do
    size_dir=$(basename "$(dirname "$(dirname "$icon")")")
    install -Dm644 "$icon" "/usr/share/icons/hicolor/$size_dir/apps/raiopdf.png"
  done < <(find "$usr/share/icons/hicolor" -path "*/apps/${icon_name}.png")
fi

install -Dm644 /dev/stdin /usr/share/applications/raiopdf.desktop <<DESKTOP
[Desktop Entry]
Type=Application
Name=RaioPDF
GenericName=PDF Editor
Comment=Free, local desktop PDF suite
Exec=$root/bin/raiopdf-shell %F
Icon=raiopdf
Terminal=false
Categories=Office;Viewer;
MimeType=application/pdf;
StartupWMClass=raiopdf-shell
StartupNotify=true
DESKTOP

command -v update-desktop-database >/dev/null && update-desktop-database -q /usr/share/applications || true
command -v gtk-update-icon-cache >/dev/null && gtk-update-icon-cache -qtf /usr/share/icons/hicolor || true

echo "RaioPDF ${version:-} installed in $root"
