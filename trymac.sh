#!/bin/bash
# Runs the app on GitHub's Mac against pretend PCs, and takes pictures.
mkdir -p shots demo; cd "$(dirname "$0")"
for a in 20 34 41; do sudo ifconfig lo0 alias 10.77.0.$a; done
screencapture -x shots/desktop.png; system_profiler SPDisplaysDataType | grep -iE "resol|metal|chip"
for n in "Study PC" "Lounge laptop" "Garage PC"; do sips -z 1080 1920 shots/desktop.png --out "demo/$n.png" > /dev/null; done
go test -c -o out/demo.test .
NRT_DEMO=$PWD/demo NRT_THERE= out/demo.test -test.run TestDemo -test.timeout 10m > shots/demo.txt 2>&1 &
cp -R "out/Next Room.app" out/Try.app
rm -f out/Try.app/Contents/MacOS/NextRoom; go build -tags try -o out/Try.app/Contents/MacOS/NextRoom .
codesign --force --sign - --identifier com.michaelgaga.nextroom --requirements '=designated => identifier "com.michaelgaga.nextroom"' out/Try.app
sleep 4
rm -rf "$HOME/Library/Application Support/Next Room"
open -n --env NRT_STAY=1 --env "NRT_SCRIPT=$PWD/trymac.txt" --env "NRT_AT=$PWD" --stdout "$PWD/shots/app.txt" --stderr "$PWD/shots/app.txt" out/Try.app
sleep 2; A=$(pgrep -f Try.app/Contents/MacOS/NextRoom)
for i in $(seq 100); do sleep 1; grep -q "script: say end" shots/app.txt && break; kill -0 $A 2>/dev/null || break; done
ps -o rss=,%cpu= -p $A
kill $A; cat shots/app.txt | cut -c1-2000 | head -150; tail -20 shots/demo.txt; cp demo/log.txt shots/ 2>/dev/null; cat demo/log.txt | tail -60
ls ~/Library/Logs/DiagnosticReports 2>/dev/null
