#!/usr/bin/env bash
# build.sh — cross-compile the three Motech Windows binaries and (optionally)
# Authenticode-sign them, then publish to the live /download dir.
#
# Usage:
#   ./build.sh            # build + sign (if cert present) + publish
#   ./build.sh --no-sign  # build + publish, skip signing
#   ./build.sh --no-publish
#
# Signing uses a self-signed Al-Abbasi Soft code-signing cert in signing/.
# A self-signed cert makes Windows show the real publisher "Al-Abbasi Soft"
# instead of "Unknown Publisher"; to fully clear SmartScreen you need an
# OV/EV cert from a CA (see signing/README.md) — drop it in as signing/cert.pfx
# and set MOTECH_PFX_PASS, this script will use it automatically.
set -euo pipefail

cd "$(dirname "$0")"
SIGN=1; PUBLISH=1
for a in "$@"; do
  case "$a" in
    --no-sign) SIGN=0 ;;
    --no-publish) PUBLISH=0 ;;
  esac
done

OUT=/tmp/motech-build
PUBDIR=/var/www/motech/download
mkdir -p "$OUT"

SIGNDIR="signing"
CRT="$SIGNDIR/motech-codesign.crt"
CHAIN="$SIGNDIR/motech-codesign-chain.crt"  # leaf + root (embed full chain)
KEY="$SIGNDIR/motech-codesign.key"
PFX="$SIGNDIR/cert.pfx"          # optional real CA cert (takes precedence)
# prefer the full chain bundle when present so the signature validates to root
[[ -f "$CHAIN" ]] && CRT="$CHAIN"
TS_URL="http://timestamp.digicert.com"

# Version is injected into the binary via ldflags so the agent can report it and
# the auto-updater can compare. Override with: VERSION=2.1.0 ./build.sh
VERSION="${VERSION:-2.0.0}"
VERFLAG="-X motech-platform/agent/internal/agent.Version=$VERSION"
echo "==> building windows binaries (version $VERSION)"
GOOS=windows GOARCH=amd64 go build -ldflags="-s -w $VERFLAG" -o "$OUT/motech-setup.exe" ./cmd/setup
GOOS=windows GOARCH=amd64 go build -ldflags="-s -w $VERFLAG" -o "$OUT/motech-connect-cli.exe" ./cmd/agent
CGO_ENABLED=1 CC=x86_64-w64-mingw32-gcc GOOS=windows GOARCH=amd64 \
  go build -ldflags="-H windowsgui -s -w $VERFLAG" -o "$OUT/motech-connect.exe" ./cmd/gui

sign_one() {
  local f="$1"
  local tmp="$f.signed"
  if [[ -f "$PFX" ]]; then
    osslsigncode sign -pkcs12 "$PFX" -pass "${MOTECH_PFX_PASS:-}" \
      -n "Motech Connect — Al-Abbasi Soft" -i "https://qfetmfdn.gensparkclaw.com" \
      -ts "$TS_URL" -in "$f" -out "$tmp"
  else
    osslsigncode sign -certs "$CRT" -key "$KEY" \
      -n "Motech Connect — Al-Abbasi Soft" -i "https://qfetmfdn.gensparkclaw.com" \
      -in "$f" -out "$tmp"   # no timestamp for self-signed (no TSA trust needed)
  fi
  mv "$tmp" "$f"
}

if [[ "$SIGN" == "1" && ( -f "$PFX" || ( -f "$CRT" && -f "$KEY" ) ) ]]; then
  echo "==> signing binaries"
  for f in motech-setup.exe motech-connect-cli.exe motech-connect.exe; do
    sign_one "$OUT/$f"
    osslsigncode verify "$OUT/$f" 2>/dev/null | grep -E "Signature verification|Subject" | head -2 || true
  done
else
  echo "==> signing skipped (no cert or --no-sign)"
fi

echo "==> md5"; md5sum "$OUT"/*.exe

if [[ "$PUBLISH" == "1" ]]; then
  echo "==> publishing to $PUBDIR"
  # ONE end-user app, ONE name: Abbasi_soft_V2.exe (V2 = version 2). This is the
  # only file a client ever downloads/installs. We remove every legacy/duplicate
  # name so there is no confusion about "which exe".
  sudo rm -f "$PUBDIR"/Alabbasi.exe "$PUBDIR"/Alabbasi_soft.exe \
             "$PUBDIR"/Abbasi_Soft_Virgin_F2.exe "$PUBDIR"/motech-connect.exe \
             "$PUBDIR"/motech-setup.exe "$PUBDIR"/motech-connect-cli.exe "$PUBDIR"/Abbasi_soft_b2.exe 2>/dev/null || true
  sudo cp "$OUT/motech-connect.exe" "$PUBDIR/Abbasi_soft_V2.exe"
  sudo chmod 755 "$PUBDIR"/Abbasi_soft_V2.exe
  echo "published:"; ls -la "$PUBDIR"/*.exe
fi
echo "==> done"
