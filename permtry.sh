#!/bin/bash
# The app opened the way a person opens it, with its own permissions, given while it runs.
cd "$(dirname "$0")"; mkdir -p shots; csrutil status
A="/Applications/Next Room.app"; rm -rf "$A"; cp -R "out/Next Room.app" "$A"; rm -f "$A"/Contents/MacOS/NextRoom
go build -tags try -o "$A"/Contents/MacOS/NextRoom .
codesign --force --sign - --identifier com.michaelgaga.nextroom --requirements '=designated => identifier "com.michaelgaga.nextroom"' "$A"
go test -c -o out/hand.test . 2>/dev/null
rm -rf "$HOME/Library/Application Support/Next Room" shots/pw.tmp
{ echo "wait 500"; echo "press Control this Mac"; echo "wait 800"; echo "press Let this Mac"; echo "wait 1500"; echo "password shots/pw.tmp"; for i in $(seq 60); do echo may; echo "wait 2000"; done; } > hand.txt
start() { open -n --env NRT_STAY=1 --env "NRT_SCRIPT=$PWD/$1" --env "NRT_AT=$PWD" --stdout "$PWD/shots/hand.txt" --stderr "$PWD/shots/hand.txt" "$A"; sleep ${2:-9}; }
hand() { echo "== $1"; NRT_HOST=$PWD/shots/pw.tmp out/hand.test -test.v -test.run TestDemoHand 2>&1 | grep "asked\|picture\|FAIL\|open"; tail -1 shots/hand.txt; }
start hand.txt
hand "nothing allowed"
DB="/Library/Application Support/com.apple.TCC/TCC.db"
echo 'identifier "com.michaelgaga.nextroom"' > r.txt; csreq -r r.txt -b r.bin; X=$(xxd -p r.bin | tr -d '\n')
give() { sudo sqlite3 "$DB" "INSERT OR REPLACE INTO access (service,client,client_type,auth_value,auth_reason,auth_version,csreq,indirect_object_identifier,flags) VALUES ('$1','com.michaelgaga.nextroom',0,2,3,1,X'$X','UNUSED',0);" && echo "gave $1"; }
sudo sqlite3 "$DB" "select service,client,auth_value from access where client like '%nextroom%'"
give kTCCServiceAccessibility; give kTCCServiceScreenCapture; sleep 4
hand "allowed while it runs"
sudo launchctl kickstart -k system/com.apple.tccd 2>&1 | tail -1; launchctl kickstart -k gui/$(id -u)/com.apple.tccd 2>&1 | tail -1; 
P=$(pgrep -f "Next Room.app/Contents"); sleep 12; echo "was $P, now $(pgrep -f 'Next Room.app/Contents')"
hand "allowed while it runs, nothing else done"
screencapture -x shots/30-after.png
cat "$HOME/Library/Application Support/Next Room/log.txt" | tail -12; ls "$HOME/Library/Application Support/Next Room"
pkill -f "Next Room.app/Contents"
