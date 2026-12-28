# Next Room

See and control your other Windows PCs over your home network, with nobody at them.

One `NextRoom.exe` does both sides. Open it on each PC, press **Let this PC be controlled** on the ones you want to reach, and **Control another PC** on the one you're using.

- Gets past the lock screen and Windows' permission questions
- Live mini windows of all your PCs, and one big picture you control
- Files, copy and paste both ways
- Screen off, Lock, Sleep, Wake, Restart and Shut down
- Sound
- Xbox controllers
- Your own name for each PC
- Updates itself

It only answers PCs on the same home network, and everything it sends is encrypted.

## Getting it

Download `NextRoom.exe` from the [newest release](https://github.com/MichaelGaga/NextRoom/releases/latest) and open it on each PC. After that every PC updates itself: the ones you control while nobody is using them, and the one you're using from the tray or with **Update**.

## Making a new version

Raise the version in `client.go` and `res/app.rc`, write what's new in `release-notes.md` and push to `main`. GitHub tests and builds it on Windows and releases it, and the PCs pick it up within about an hour.

## Building it yourself

From Linux, with Go and `binutils-mingw-w64-x86-64`: `./build.sh` makes `out/NextRoom.exe`.

`go test .` runs the tests. Those ending in `_windows_test.go` need Windows.
