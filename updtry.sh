#!/bin/bash
# The app updates itself from a pretend release, and refuses one that doesn't run.
cd "$(dirname "$0")"; mkdir -p shots srv/latest/download srv/download/v9.1 srv/download/v9.2
cp -R "out/Next Room.app" out/Host.app; rm -f out/Host.app/Contents/MacOS/NextRoom; go build -tags try -o out/Host.app/Contents/MacOS/NextRoom . ; codesign --force --sign - --identifier com.michaelgaga.nextroom out/Host.app
make() { # version file
  rm -rf out/u; mkdir out/u; cp -R out/Host.app "out/u/Next Room.app"
  if [ "$1" = bad ]; then echo nonsense > "out/u/Next Room.app/Contents/MacOS/NextRoom"
  else rm -f "out/u/Next Room.app/Contents/MacOS/NextRoom"; go build -tags try -ldflags "-X main.version=$1" -o "out/u/Next Room.app/Contents/MacOS/NextRoom" . ; fi
  codesign --force --sign - --identifier com.michaelgaga.nextroom --requirements '=designated => identifier "com.michaelgaga.nextroom"' "out/u/Next Room.app" 2>/dev/null
  ditto -c -k --keepParent "out/u/Next Room.app" "$2"
}
say() { echo "{\"Version\":\"$1\",\"Sum\":\"$(printf %064d 0)\",\"Mac\":\"$(shasum -a 256 srv/download/v$1/NextRoom-Mac.zip | cut -d' ' -f1)\"}" > srv/latest/download/latest.json; }
make 9.1 srv/download/v9.1/NextRoom-Mac.zip
make bad srv/download/v9.2/NextRoom-Mac.zip
say 9.1; cat srv/latest/download/latest.json; L="$HOME/Library/Application Support/Next Room/log.txt"; rm -f "$L"
(cd srv && python3 -m http.server 8099 > /dev/null 2>&1) & S=$!
for i in $(seq 60); do curl -sfm 2 http://127.0.0.1:8099/latest/download/latest.json > /dev/null && break; sleep 1; done
rm -rf "/Applications/Next Room.app"; cp -R out/Host.app "/Applications/Next Room.app"
export NRT_FROM=http://127.0.0.1:8099
is() { "/Applications/Next Room.app/Contents/MacOS/NextRoom" --version; }
echo "before: $(is)"
"/Applications/Next Room.app/Contents/MacOS/NextRoom" --tray & P=$!
for i in $(seq 45); do sleep 1; [ "$(is)" = 9.1 ] && break; done
sleep 4; echo "after: $(is), old one running: $(kill -0 $P 2>/dev/null && echo yes || echo no), new one: $(pgrep -fl 'Applications/Next Room.app')"
cat "$L"; cat "$HOME/Library/Application Support/Next Room/options.json"; curl -s http://127.0.0.1:8099/latest/download/latest.json
pkill -f 'Applications/Next Room.app'; sleep 1
echo; ls -la "/Applications/Next Room.app/Contents/MacOS"; rm -rf "/Applications/Next Room.app"; cp -R out/Host.app "/Applications/Next Room.app"; say 9.2
"/Applications/Next Room.app/Contents/MacOS/NextRoom" --tray & P=$!
sleep 32; echo "after a broken one: $(is), still running: $(kill -0 $P 2>/dev/null && echo yes || echo no)"; ls /Applications | grep -i next
cat "$L"; kill $P $S; codesign -d -r- "/Applications/Next Room.app" 2>&1 | tail -1
