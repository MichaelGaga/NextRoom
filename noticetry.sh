#!/bin/bash
mkdir -p shots; cd "$(dirname "$0")"
clang -fobjc-arc -framework Cocoa -x objective-c -o out/target target.m.txt || exit 1
cat > host.txt <<'X'
wait 500
press Control this Mac
wait 800
press Let this Mac
wait 1500
password shots/pw.tmp
say on
wait 80000
say end
X
cp -R "out/Next Room.app" out/Host.app; rm -f out/Host.app/Contents/MacOS/NextRoom; go build -tags try -o out/Host.app/Contents/MacOS/NextRoom . || exit 1
codesign --force --sign - --identifier com.michaelgaga.nextroom out/Host.app
go test -c -o out/host.test . || exit 1
rm -rf "$HOME/Library/Application Support/Next Room"
NRT_STAY=1 NRT_SCRIPT=$PWD/host.txt NRT_AT=$PWD out/Host.app/Contents/MacOS/NextRoom > shots/hostapp.txt 2>&1 &
A=$!
for i in $(seq 25); do sleep 1; grep -q "script: say on" shots/hostapp.txt && break; done
: > shots/target.txt; out/target >> shots/target.txt 2>&1 & T=$!
sleep 2
S=$(osascript -e 'tell application "Finder" to get bounds of window of desktop'); echo "desktop $S"
export NRT_W=$(echo $S | cut -d, -f3 | tr -d ' ') NRT_H=$(echo $S | cut -d, -f4 | tr -d ' ')
rm -f shots/target.txt; NRT_STOP=95 NRT_HOST=$PWD/shots/pw.tmp out/host.test -test.v -test.run TestDemoNoticeMac -test.timeout 60s 2>&1 | tail -90
kill $A $T; rm -f shots/pw.tmp; head -20 shots/hostapp.txt
cat "$HOME/Library/Application Support/Next Room/notice.json"; tail -5 "$HOME/Library/Application Support/Next Room/log.txt"; true
