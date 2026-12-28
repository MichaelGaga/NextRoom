package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	svcName  = "NextRoom"
	ruleName = "Next Room"
	oldName  = "NextRoomTest" // version 0.1
	oldRule  = "Next Room Test"
)

type settings struct {
	Salt, Key, ID string
	Allowed       []pass
	Cards         map[string]string `json:",omitempty"` // which network cards can wake this PC
}

func programs() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		d = `C:\Program Files`
	}
	return d
}
func home() string         { return filepath.Join(programs(), "Next Room") }
func oldHome() string      { return filepath.Join(programs(), "Next Room Test") }
func installedExe() string { return filepath.Join(home(), "NextRoom.exe") }
func secretDir() string    { return filepath.Join(home(), "private") }
func settingsFile() string { return filepath.Join(secretDir(), "settings.json") }
func logFile() string      { return filepath.Join(secretDir(), "log.txt") }

func logf(f string, a ...any) {
	st, err := os.Stat(logFile())
	if err == nil && st.Size() > 1<<20 {
		os.Remove(logFile())
	}
	w, err := os.OpenFile(logFile(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer w.Close()
	fmt.Fprintf(w, time.Now().Format("02-Jan-2006 15:04:05 ")+f+"\n", a...)
}

func quiet(name string, args ...string) error {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	c := exec.Command(filepath.Join(sys, name), args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := c.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w %s", name, err, out)
	}
	return nil
}

func stopService(s *mgr.Service) {
	s.Control(svc.Stop)
	for i := 0; i < 50; i++ {
		q, err := s.Query()
		if err != nil || q.State == svc.Stopped {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func readSettings(file string) (settings, bool) {
	var s settings
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &s) != nil {
		return s, false
	}
	salt, e1 := hex.DecodeString(s.Salt)
	key, e2 := hex.DecodeString(s.Key)
	return s, e1 == nil && e2 == nil && len(salt) == 16 && len(key) == 32
}

func writeSettings(s settings) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.WriteFile(settingsFile()+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(settingsFile()+".new", settingsFile())
}

// withSettings lets one program at a time read the settings, and save them if f says so.
func withSettings(f func(*settings) bool) error {
	l, err := os.OpenFile(filepath.Join(secretDir(), "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer l.Close() // this lets go of the lock too
	if err := windows.LockFileEx(windows.Handle(l.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
		return err
	}
	s, ok := readSettings(settingsFile())
	if !ok {
		return errors.New("the settings are missing or damaged")
	}
	if f(&s) {
		return writeSettings(s)
	}
	return nil
}

func allowedPCs() (list []pass, err error) {
	err = withSettings(func(s *settings) bool { list = s.Allowed; return false })
	return
}

func disallow(id string) error {
	return withSettings(func(s *settings) bool {
		s.Allowed = slices.DeleteFunc(s.Allowed, func(p pass) bool { return p.ID == id })
		return true
	})
}

// setUp runs with administrator rights. It returns the new password, or nothing if this PC
// keeps the one it had.
func setUp(fresh bool) (string, error) {
	m, err := mgr.Connect()
	if err != nil {
		return "", fmt.Errorf("Windows didn't give permission to set up: %w", err)
	}
	defer m.Disconnect()
	if s, err := m.OpenService(svcName); err == nil {
		stopService(s)
		s.Close()
	}
	if s, err := m.OpenService(oldName); err == nil { // it would keep the door busy
		stopService(s)
		s.Close()
	}
	me, err := os.Executable()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(home(), 0o755); err != nil {
		return "", err
	}
	if !same(me, installedExe()) {
		if err := copyFile(me, installedExe()); err != nil {
			return "", fmt.Errorf("copying the app: %w", err)
		}
	}
	if err := os.MkdirAll(secretDir(), 0o700); err != nil {
		return "", err
	}
	// Only Windows itself and administrators may look in here.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return "", err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return "", err
	}
	if err := windows.SetNamedSecurityInfo(secretDir(), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return "", fmt.Errorf("closing off the settings: %w", err)
	}
	pw := ""
	set, ok := readSettings(settingsFile())
	if !ok {
		set, ok = readSettings(filepath.Join(oldHome(), "private", "settings.json"))
	}
	if !ok || fresh {
		salt := randomBytes(16)
		pw = newPassword()
		set.Salt, set.Key = hex.EncodeToString(salt), hex.EncodeToString(passwordKey(pw, salt))
	}
	if set.ID == "" {
		set.ID = hex.EncodeToString(randomBytes(16))
	}
	set.Cards = readyToWake()
	if err := writeSettings(set); err != nil {
		return "", err
	}
	quiet("netsh.exe", "advfirewall", "firewall", "delete", "rule", "name="+ruleName)
	if err := quiet("netsh.exe", "advfirewall", "firewall", "add", "rule", "name="+ruleName, "dir=in", "action=allow",
		"program="+installedExe(), "protocol=TCP", fmt.Sprintf("localport=%d", port), "remoteip=localsubnet", "profile=any"); err != nil {
		return "", fmt.Errorf("the firewall rule: %w", err)
	}
	s, err := m.OpenService(svcName)
	if err != nil {
		s, err = m.CreateService(svcName, installedExe(), mgr.Config{StartType: mgr.StartAutomatic, DisplayName: "Next Room",
			Description: "Lets your other PC control this one, with a password. Remove it from the Next Room app."}, "--service")
		if err != nil {
			return "", fmt.Errorf("adding the background part: %w", err)
		}
	} else if err := startType(s, mgr.StartAutomatic); err != nil {
		s.Close()
		return "", err
	}
	defer s.Close()
	if err := s.Start("--service"); err != nil {
		return "", fmt.Errorf("starting the background part: %w", err)
	}
	wipe(m, oldName, oldRule, oldHome(), "NextRoomTest.exe")
	return pw, nil
}

func startType(s *mgr.Service, t uint32) error {
	const same = windows.SERVICE_NO_CHANGE
	if err := windows.ChangeServiceConfig(s.Handle, same, t, same, nil, nil, nil, nil, nil, nil, nil); err != nil {
		return fmt.Errorf("changing the background part: %w", err)
	}
	return nil
}

// selfCheck connects to this PC the way the other one will.
func selfCheck() error {
	set, ok := readSettings(settingsFile())
	if !ok {
		return errors.New("the settings weren't saved")
	}
	key, _ := hex.DecodeString(set.Key)
	last := errors.New("no reason given")
	for i := 0; i < 15; i++ {
		time.Sleep(700 * time.Millisecond)
		raw, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
		if err != nil {
			last = err
			continue
		}
		l, err := proveKey(raw, nil, func([]byte) []byte { return key })
		if err != nil {
			raw.Close()
			last = err
			continue
		}
		defer l.c.Close()
		l.send(cName, []byte("This PC"))
		for start := time.Now(); ; {
			k, b, err := l.read(maxMessage, 8*time.Second)
			if err == nil && k != mFrame && time.Since(start) > 10*time.Second {
				err = last
			}
			if err != nil {
				return fmt.Errorf("it started but sent no picture: %w", err)
			}
			if k == mFrame {
				return nil
			}
			if k == mNote {
				last = errors.New(string(b))
			}
		}
	}
	return fmt.Errorf("the background part didn't answer: %w", last)
}

func remove() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	wipe(m, oldName, oldRule, oldHome(), "NextRoomTest.exe")
	return wipe(m, svcName, ruleName, home(), "NextRoom.exe")
}

func wipe(m *mgr.Mgr, name, rule, dir, exe string) error {
	if s, err := m.OpenService(name); err == nil {
		stopService(s)
		lightsBack()
		err = s.Delete()
		s.Close()
		if err != nil && err != windows.ERROR_SERVICE_MARKED_FOR_DELETE {
			return err
		}
	}
	quiet("netsh.exe", "advfirewall", "firewall", "delete", "rule", "name="+rule)
	for i := 0; i < 20; i++ {
		os.RemoveAll(filepath.Join(dir, "private"))
		for _, more := range []string{"", ".old", ".new"} {
			os.Remove(filepath.Join(dir, exe+more))
		}
		os.Remove(dir)
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("the folder %s couldn't be deleted", dir)
}

func same(a, b string) bool {
	x, e1 := os.Stat(a)
	y, e2 := os.Stat(b)
	return e1 == nil && e2 == nil && os.SameFile(x, y)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	var out *os.File
	for i := 0; i < 20; i++ { // the old copy can take a moment to let go
		if out, err = os.Create(to); err == nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// The background part. It can't see the screen itself, so it keeps an agent running
// in whichever session is at the screen, sign-in screen included.
type service struct{}

func (service) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	job, err := killWithMe()
	if err != nil {
		logf("job: %v", err)
	}
	var agent windows.Handle
	session := uint32(0xFFFFFFFF)
	var began time.Time
	end := func() {
		if agent != 0 {
			windows.TerminateProcess(agent, 0)
			windows.WaitForSingleObject(agent, 3000)
			windows.CloseHandle(agent)
			agent = 0
		}
	}
	defer end()
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case r := <-req:
			switch r.Cmd {
			case svc.Interrogate:
				st <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				st <- svc.Status{State: svc.StopPending}
				return false, 0
			}
		case <-tick.C:
			now := windows.WTSGetActiveConsoleSessionId()
			if agent != 0 {
				if ev, _ := windows.WaitForSingleObject(agent, 0); ev == windows.WAIT_OBJECT_0 {
					logf("agent ended")
					end()
				} else if now != session {
					logf("screen moved from session %d to %d", session, now)
					end()
				}
			}
			if agent == 0 && now != 0xFFFFFFFF && time.Since(began) > 2*time.Second {
				began, session = time.Now(), now
				if agent, err = startAgent(now); err != nil {
					logf("agent in session %d: %v", now, err)
					agent = 0
				} else if job != 0 {
					windows.AssignProcessToJobObject(job, agent)
				}
			}
		}
	}
}

func killWithMe() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	// Only the agent goes down with the service, not what it starts for the person signed in.
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
		LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK}}
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return job, err
}

func startAgent(session uint32) (windows.Handle, error) {
	var mine, tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &mine); err != nil {
		return 0, err
	}
	defer mine.Close()
	if err := windows.DuplicateTokenEx(mine, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &tok); err != nil {
		return 0, err
	}
	defer tok.Close()
	if err := windows.SetTokenInformation(tok, windows.TokenSessionId, (*byte)(unsafe.Pointer(&session)), 4); err != nil {
		return 0, fmt.Errorf("session: %w", err)
	}
	// With this its bar, its question and the black cover stay above the Start menu too.
	on := uint32(1)
	if windows.SetTokenInformation(tok, windows.TokenUIAccess, (*byte)(unsafe.Pointer(&on)), 4) == nil {
		if h, err := launch(tok, installedExe(), "--agent"); err == nil {
			return h, nil
		}
		on = 0
		windows.SetTokenInformation(tok, windows.TokenUIAccess, (*byte)(unsafe.Pointer(&on)), 4)
	}
	return launch(tok, installedExe(), "--agent")
}

// switchOff is what Stop does: off now, and still off after a restart.
func switchOff() {
	m, err := mgr.Connect()
	if err != nil {
		os.Exit(0)
	}
	if s, err := m.OpenService(svcName); err == nil {
		startType(s, mgr.StartManual)
		s.Control(svc.Stop)
	}
}
