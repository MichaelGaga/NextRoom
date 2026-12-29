#!/bin/bash
# Makes "out/Next Room.app" and out/NextRoom-Mac.zip, on a Mac.
set -e
cd "$(dirname "$0")"
version=$(sed -n 's/^var version = "\(.*\)"$/\1/p' client.go)
app="out/Next Room.app"
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
export MACOSX_DEPLOYMENT_TARGET=13.0
for arch in arm64 amd64; do
  GOOS=darwin GOARCH=$arch CGO_ENABLED=1 CC="clang -arch ${arch/amd64/x86_64}" go build -trimpath -ldflags "-s -w $NR_LD" -o "out/mac-$arch" .
done
lipo -create -output "$app/Contents/MacOS/NextRoom" out/mac-arm64 out/mac-amd64
rm out/mac-arm64 out/mac-amd64
sed "s/VERSION/$version/" res/Info.plist > "$app/Contents/Info.plist"
cp res/icon.icns "$app/Contents/Resources/"
# There's no paid Apple certificate, so it's signed without one. The line about the
# identifier lets macOS see a new version as the same app, so what was allowed stays allowed.
codesign --force --sign - --identifier com.michaelgaga.nextroom --requirements '=designated => identifier "com.michaelgaga.nextroom"' "$app"
rm -f out/NextRoom-Mac.zip
ditto -c -k --keepParent "$app" out/NextRoom-Mac.zip
ls -la out
