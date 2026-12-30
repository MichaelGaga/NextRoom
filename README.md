# Next Room

See and control your other computers over your home network, with nobody at them. Windows PCs and Macs, in any mix.

One app does both sides. Open it on each computer, let the ones you want to reach be controlled, and pick them on the one you're using.

- Gets past the lock screen and Windows' permission questions
- Live mini windows of all your PCs, and one big picture you control
- Files, copy and paste both ways
- Screen off, Lock, Sleep, Wake, Restart and Shut down
- Sound
- Full screen, with every key for the other computer
- Xbox controllers
- Your own name for each PC
- Updates itself

It only answers computers on the same home network, and everything it sends is encrypted.

## Getting it

**Windows:** download `NextRoom.exe` from the [newest release](https://github.com/MichaelGaga/NextRoom/releases/latest) and open it on each PC. Press **Let this PC be controlled** on the ones you want to reach, and **Control another PC** on the one you're using.

**Mac:** download `NextRoom-Mac.zip` from the same place, open it, and open Next Room. macOS says it can't check the app, because it isn't signed with a paid Apple certificate. Go to System Settings, Privacy & Security, scroll down and press **Open Anyway**. It needs macOS 13 or newer.

To control the Mac itself, press **Control this Mac** in it and turn it on. Then press **Allow** for seeing the screen and for using the mouse and keyboard. After a restart, someone has to sign in to the Mac before it can be reached. Controllers can be used from a Mac, not on one.

After that every computer updates itself: the ones you control while nobody is using them, and the one you're using from the tray or menu bar, or when you press **Update** at the bottom of the window.

## Making a new version

Raise the version in `client.go` and `res/app.rc`, write what's new in `release-notes.md` and push to `main`. GitHub tests and builds it on Windows and on a Mac and releases it, and your computers pick it up within about an hour.

## Building it yourself

From Linux, with Go and `binutils-mingw-w64-x86-64`: `./build.sh` makes `out/NextRoom.exe`. On a Mac, with Go and Xcode's command line tools: `./build-mac.sh` makes `out/Next Room.app`.

`go test .` runs the tests. Those ending in `_windows_test.go` need Windows, and `_darwin` files need a Mac.
