#!/bin/bash
# Full screen on GitHub's Mac, with real key presses.
mkdir -p shots demo; cd "$(dirname "$0")"
for a in 20 34 41; do sudo ifconfig lo0 alias 10.77.0.$a; done
screencapture -x shots/desktop.png
for n in "Study PC" "Lounge laptop" "Garage PC"; do sips -z 1080 1920 shots/desktop.png --out "demo/$n.png" > /dev/null; done
go test -c -o out/demo.test . || exit 1
NRT_DEMO=$PWD/demo NRT_THERE= out/demo.test -test.run 'TestDemo$' -test.timeout 10m > shots/demo.txt 2>&1 &
cp -R "out/Next Room.app" out/Try.app
rm -f out/Try.app/Contents/MacOS/NextRoom; go build -tags try -o out/Try.app/Contents/MacOS/NextRoom . || exit 1
codesign --force --sign - --identifier com.michaelgaga.nextroom out/Try.app
open -a TextEdit; sleep 4
rm -rf "$HOME/Library/Application Support/Next Room"
cat > full.txt <<'X'
wait 2500
shot shots/39-start.png
move 557 441
tap
wait 700
into 1
type 10.77.0.20
into 2
type pass-a
shot shots/39-typed.png
press Connect
wait 4000
where before
shot shots/40-window.png
press Full screen
wait 1200
where full
shot shots/41-full.png
move 500 500
wait 3500
shot shots/42-bare.png
say KEYS: Command+Tab
hold 55 48
let 48 55
wait 1200
where after Command+Tab
say KEYS: Option+Tab
hold 58 48
let 48 58
wait 600
say KEYS: Command+Space
hold 55 49
let 49 55
wait 1500
where after Command+Space
shot shots/43-space.png
say KEYS: Control+Up
hold 59 126
let 126 59
wait 1500
shot shots/44-up.png
say KEYS: Command+H then Command+Q then Command+M
hold 55 4
let 4 55
hold 55 12
let 12 55
hold 55 46
let 46 55
wait 800
where after those
move 500 0
wait 900
where top
shot shots/45-top.png
press Command+Tab here
wait 500
hold 55 48
let 48 55
wait 1200
where after Command+Tab when allowed
shot shots/46-out.png
press Command+Tab here
wait 500
press Exit full screen
wait 900
where after leaving
shot shots/47-back.png
say end
X
NRT_STAY=1 NRT_SCRIPT=$PWD/full.txt NRT_AT=$PWD out/Try.app/Contents/MacOS/NextRoom > shots/app.txt 2>&1 &
A=$!
for i in $(seq 90); do sleep 1; grep -q "script: say end" shots/app.txt && break; kill -0 $A 2>/dev/null || break; done
kill $A; cut -c1-600 shots/app.txt | head -80; tail -5 shots/demo.txt; grep key demo/log.txt | tr '\n' ';'
ls ~/Library/Logs/DiagnosticReports 2>/dev/null
true
