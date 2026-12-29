#!/bin/bash
# This Mac controlled by another program on it.
mkdir -p shots; cd "$(dirname "$0")"
: > shots/type.txt
cat > host.txt <<'X'
wait 500
press Control this Mac
wait 800
press Let this Mac
wait 1500
shot shots/10-share.png
password shots/pw.tmp
say on
wait 80000
shot shots/11-share-later.png
say end
X
rm -rf out/Host.app; cp -R "out/Next Room.app" out/Host.app 2>/dev/null || mkdir -p out/Host.app/Contents/MacOS
rm -f out/Host.app/Contents/MacOS/NextRoom; go build -tags try -o out/Host.app/Contents/MacOS/NextRoom .
codesign --force --sign - --identifier com.michaelgaga.nextroom out/Host.app
go test -c -o out/host.test .
rm -rf "$HOME/Library/Application Support/Next Room"
defaults write com.apple.TextEdit RichText -int 0
defaults write com.apple.TextEdit NSAutomaticSpellingCorrectionEnabled -bool false
defaults write com.apple.TextEdit NSAutomaticCapitalizationEnabled -bool false
# started from here, so it may use what this shell may
NRT_STAY=1 NRT_SCRIPT=$PWD/host.txt NRT_AT=$PWD out/Host.app/Contents/MacOS/NextRoom > shots/hostapp.txt 2>&1 &
A=$!
for i in $(seq 25); do sleep 1; grep -q "script: say on" shots/hostapp.txt && break; done
NRT_HOST=$PWD/shots/pw.tmp out/host.test -test.v -test.run TestDemoHost -test.count 2 -test.timeout 110s 2>&1 | tail -60
rm -f shots/pw.tmp
sleep 3; kill $A
cat shots/hostapp.txt | head -60
cat "$HOME/Library/Application Support/Next Room/log.txt" | tail -40
