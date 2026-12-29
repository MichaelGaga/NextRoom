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
NRT_HOST=$PWD/shots/pw.tmp out/host.test -test.v -test.run TestDemoClicks -test.timeout 60s 2>&1 | tail -90
kill $A $T; rm -f shots/pw.tmp; head -20 shots/hostapp.txt
echo "=== from the Mac to a pretend PC"
for a in 20 34 41; do sudo ifconfig lo0 alias 10.77.0.$a; done
mkdir -p demo; screencapture -x shots/desktop.png
for n in "Study PC" "Lounge laptop" "Garage PC"; do sips -z 1080 1920 shots/desktop.png --out "demo/$n.png" > /dev/null; done
NRT_DEMO=$PWD/demo NRT_THERE= out/host.test -test.run 'TestDemo$' -test.timeout 10m > shots/demo.txt 2>&1 &
sleep 3; rm -rf "$HOME/Library/Application Support/Next Room"
cat > click.txt <<'X'
wait 2500
shot shots/60-start.png
move 557 441
tap
wait 700
into 1
type 10.77.0.20
into 2
type pass-a
press Connect
wait 4000
pic 25 75
wait 300
press Full screen
wait 1200
move 300 400
tap
wait 300
tap
tap
wait 300
hold 59
tap
let 59
wait 300
move 900 950
tap
wait 500
say end
X
NRT_STAY=1 NRT_SCRIPT=$PWD/click.txt NRT_AT=$PWD out/Host.app/Contents/MacOS/NextRoom > shots/app.txt 2>&1 &
A=$!
for i in $(seq 40); do sleep 1; grep -q "script: say end" shots/app.txt && break; done
kill $A; cut -c1-300 shots/app.txt; cat demo/log.txt; true
