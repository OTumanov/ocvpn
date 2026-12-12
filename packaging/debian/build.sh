#!/usr/bin/env bash
# Сборка .deb из исходников (работает на любом Debian/Ubuntu с dpkg-deb).
# Не устанавливает и ничего не запускает — только собирает dist/ocvpn-*.deb
# Использование: build.sh [VERSION] [ARCH] [PROBE_BIN]
#   ARCH      — amd64|arm64 (по умолчанию: dpkg --print-architecture или amd64)
#   PROBE_BIN — путь к ocvpn-probe для включения в пакет (опционально; авто-поиск в dist/)
set -euo pipefail

VER="${1:-1.4.0}"
ARCH="${2:-$(dpkg --print-architecture 2>/dev/null || echo amd64)}"
PROBE_BIN="${3:-${OCVPN_PROBE_BIN_PKG:-}}"
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
STAGE="$(mktemp -d /tmp/ocvpn-deb-XXXXXX)"
DIST="$REPO/dist"
trap 'rm -rf "$STAGE"' EXIT

PKGDIR="$STAGE/ocvpn_${VER}_${ARCH}"
mkdir -p "$PKGDIR/DEBIAN" "$PKGDIR/usr/local/bin" \
         "$PKGDIR/lib/systemd/system" "$PKGDIR/usr/share/doc/ocvpn" \
         "$PKGDIR/etc/logrotate.d"
# dpkg-deb требует на DEBIAN права 0755..0775 (при umask 027 было бы 0750)
chmod 755 "$PKGDIR/DEBIAN"

sed -e "s/^Version:.*/Version: $VER/" \
    -e "s/^Architecture:.*/Architecture: ${DEB_HOST_ARCH:-$ARCH}/" \
    "$REPO/packaging/debian/control" > "$PKGDIR/DEBIAN/control"
install -m 0755 "$REPO/packaging/debian/postinst" "$PKGDIR/DEBIAN/postinst"
install -m 0755 "$REPO/packaging/debian/prerm" "$PKGDIR/DEBIAN/prerm"
install -m 0755 "$REPO/ocvpn.sh" "$PKGDIR/usr/local/bin/ocvpn"
install -m 0644 "$REPO/packaging/debian/ocvpn.service" "$PKGDIR/lib/systemd/system/ocvpn.service"
install -m 0644 "$REPO/packaging/debian/ocvpn.logrotate" "$PKGDIR/etc/logrotate.d/ocvpn"
install -m 0644 "$REPO/README.md" "$PKGDIR/usr/share/doc/ocvpn/README.md"
install -m 0644 "$REPO/LICENSE" "$PKGDIR/usr/share/doc/ocvpn/copyright" 2>/dev/null || true

# Опциональный бинарь ocvpn-probe (per-arch). Если не передан — ищем типичные пути.
if [[ -z "$PROBE_BIN" ]]; then
    for cand in \
        "$REPO/dist/ocvpn-probe-linux-${ARCH}" \
        "$REPO/dist/ocvpn-probe-${ARCH}" \
        "$REPO/ocvpn-probe"; do
        if [[ -f "$cand" ]]; then
            PROBE_BIN="$cand"
            break
        fi
    done
fi
if [[ -n "$PROBE_BIN" ]]; then
    [[ -f "$PROBE_BIN" ]] || { echo "PROBE_BIN не найден: $PROBE_BIN" >&2; exit 1; }
    install -m 0755 "$PROBE_BIN" "$PKGDIR/usr/local/bin/ocvpn-probe"
    echo "Включён бинарь: $PROBE_BIN -> /usr/local/bin/ocvpn-probe"
else
    echo "Предупреждение: ocvpn-probe не включён в пакет (бинарь не найден). Задайте PROBE_BIN или 3-й аргумент." >&2
fi

mkdir -p "$DIST"
OUT_DEB="$DIST/ocvpn-${VER}-${ARCH}.deb"
dpkg-deb --build "$PKGDIR" "$OUT_DEB"
echo "Готово: $OUT_DEB"
dpkg-deb -I "$OUT_DEB"
dpkg-deb -c "$OUT_DEB"
