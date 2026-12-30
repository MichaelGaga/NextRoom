#!/bin/bash
# The Update button on a real Mac: offline, up to date, and a new version, with "Keep it up to date" off.
cd "$(dirname "$0")"; mkdir -p shots srv/latest/download srv/download/v9.1 out/u
cp -R "out/Next Room.app" out/Host.app; rm -f out/Host.app/Contents/MacOS/NextRoom; go build -tags try -o out/Host.app/Contents/MacOS/NextRoom . || exit 1
codesign --force --sign - --identifier com.michaelgaga.nextroom out/Host.app
cp -R out/Host.app "out/u/Next Room.app"; rm -f "out/u/Next Room.app/Contents/MacOS/NextRoom"
go build -tags try -ldflags "-X main.version=9.1" -o "out/u/Next Room.app/Contents/MacOS/NextRoom" .
codesign --force --sign - --identifier com.michaelgaga.nextroom --requirements '=designated => identifier "com.michaelgaga.nextroom"' "out/u/Next Room.app" 2>/dev/null
ditto -c -k --keepParent "out/u/Next Room.app" srv/download/v9.1/NextRoom-Mac.zip
sum=$(shasum -a 256 srv/download/v9.1/NextRoom-Mac.zip | cut -d' ' -f1)
tell() { echo "{\"Version\":\"$1\",\"Sum\":\"$(printf %064d 0)\",\"Mac\":\"$sum\"}" > srv/latest/download/latest.json; }
APP="/Applications/Next Room.app"; is() { "$APP/Contents/MacOS/NextRoom" --version; }
D="$HOME/Library/Application Support/Next Room"; rm -rf "$D" "$APP"; cp -R out/Host.app "$APP"
export NRT_FROM=http://127.0.0.1:8099 NRT_AT=$PWD
cat > a.txt <<'S'
wait 1500
press Keep it
wait 500
shot shots/1.png
press Update
wait 2500
shot shots/2.png
S
sed -e 's/1.png/3.png/;s/2.png/4.png/;/Keep it/d' a.txt > b.txt
sed -e 's/1.png/5.png/;s/2.png/6.png/;/Keep it/d' a.txt > c.txt
echo "before: $(is)"
NRT_SCRIPT=$PWD/a.txt "$APP/Contents/MacOS/NextRoom" & P=$!; sleep 13; kill $P
cat "$D/options.json"; echo
(cd srv && python3 -m http.server 8099 2> ../shots/web.txt >/dev/null) & S=$!
for i in $(seq 60); do curl -sfm 2 http://127.0.0.1:8099/ > /dev/null && break; sleep 1; done
tell "$(is)"
NRT_SCRIPT=$PWD/b.txt "$APP/Contents/MacOS/NextRoom" & P=$!; sleep 13; kill $P
tell 9.1
NRT_SCRIPT=$PWD/c.txt "$APP/Contents/MacOS/NextRoom" & P=$!; sleep 22
echo "after: $(is), old one running: $(kill -0 $P 2>/dev/null && echo yes || echo no)"; pgrep -fl 'Applications/Next Room.app'
screencapture -x shots/7.png; cat "$D/log.txt" shots/web.txt; kill $S; pkill -f 'Applications/Next Room.app'; true
