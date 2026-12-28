# Next Room

See and control your other Windows PCs over your home network, with nobody at them.

One `NextRoom.exe` does both sides. Open it on each PC, press **Let this PC be controlled** on the ones you want to reach, and **Control another PC** on the one you're using.

- Gets past the lock screen and Windows' permission questions
- Live mini windows of all your PCs, and one big picture you control
- Files, copy and paste both ways
- Screen off, Lock, Sleep, Wake, Restart and Shut down
- Xbox controllers

It only answers PCs on the same home network, and everything it sends is encrypted.

## Building it

From Linux, with Go and `binutils-mingw-w64-x86-64`: `./build.sh` makes `out/NextRoom.exe`.

`go test .` runs the tests. Those ending in `_windows_test.go` need Windows.
