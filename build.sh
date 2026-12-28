#!/bin/bash
# Makes NextRoom.exe from Linux.
set -e
cd "$(dirname "$0")"
x86_64-w64-mingw32-windres --preprocessor="$PWD/pp.sh" res/app.rc -O coff -o rsrc_windows_amd64.syso
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui" -o out/NextRoom.exe .
ls -la out
