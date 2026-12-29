//go:build !windows && !darwin

package main

func main() {}

// Only so the shared parts can be tested here.
func logf(string, ...any)  {}
func settingsFile() string { f, _ := savedFile(); return f + ".mine" }
func askChanged()          {}
func withSettings(f func(*settings) bool) error {
	s, ok := readSettings(settingsFile())
	if !ok {
		return errClip
	}
	if f(&s) {
		return writeSettings(s)
	}
	return nil
}
func listenHere(func([]byte), <-chan struct{}) error { return errNoSound }
