#!/bin/sh
# Assembles bin/Plandillo.app around a built plandillo-desktop binary and signs it ad hoc (a runnable local build;
# the release job signs and notarizes with the Developer ID). Usage: bundle.sh <binary> <version>
set -eu
bin=$1
version=$2
here=$(cd "$(dirname "$0")" && pwd)
app=bin/Plandillo.app
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp "$bin" "$app/Contents/MacOS/plandillo-desktop"
sed "s/\${VERSION}/$version/g" "$here/Info.plist" > "$app/Contents/Info.plist"
# The icon set is drawn from the 512 px PNG the web app ships; iconutil wants every size present.
iconset=$(mktemp -d)/icon.iconset
mkdir -p "$iconset"
for size in 16 32 128 256 512; do
  sips -z $size $size web/public/plandillo-icon-512.png --out "$iconset/icon_${size}x${size}.png" >/dev/null
  double=$((size * 2))
  if [ $double -le 512 ]; then
    sips -z $double $double web/public/plandillo-icon-512.png --out "$iconset/icon_${size}x${size}@2x.png" >/dev/null
  fi
done
cp web/public/plandillo-icon-512.png "$iconset/icon_512x512@2x.png"
iconutil -c icns "$iconset" -o "$app/Contents/Resources/icon.icns"
codesign --force --deep --sign - "$app"
echo "$app"
