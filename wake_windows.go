package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	powrprof         = windows.NewLazySystemDLL("powrprof.dll")
	pSetSuspendState = powrprof.NewProc("SetSuspendState")
	pPwrCapabilities = powrprof.NewProc("GetPwrCapabilities")
)

type card struct {
	mac   string
	wired bool
	ips   []string
}

func cards() (out []card) {
	n := uint32(32 << 10)
	for i := 0; i < 4; i++ {
		b := make([]byte, n)
		p := (*windows.IpAdapterAddresses)(unsafe.Pointer(&b[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET, 0, 0, p, &n)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return
		}
		for ; p != nil; p = p.Next {
			wired := p.IfType == windows.IF_TYPE_ETHERNET_CSMACD
			if !wired && p.IfType != windows.IF_TYPE_IEEE80211 || p.OperStatus != windows.IfOperStatusUp || p.PhysicalAddressLength != 6 {
				continue
			}
			c := card{mac: net.HardwareAddr(append([]byte{}, p.PhysicalAddress[:6]...)).String(), wired: wired}
			for a := p.FirstUnicastAddress; a != nil; a = a.Next {
				c.ips = append(c.ips, a.Address.IP().String())
			}
			out = append(out, c)
		}
		return
	}
	return
}

// aboutWaking is what this PC tells the one that has just connected to mine.
func aboutWaking(mine string) waker {
	w := waker{Sleep: canSleep()}
	set, _ := readSettings(settingsFile())
	for _, c := range cards() {
		used := false
		for _, ip := range c.ips {
			used = used || ip == mine
		}
		if used {
			w.Macs = append([]string{c.mac}, w.Macs...)
			w.Wired, w.Card = c.wired, set.Cards[c.mac]
		} else if len(w.Macs) < 4 {
			w.Macs = append(w.Macs, c.mac)
		}
	}
	if len(w.Macs) == 0 && extra != "" { // only when trying it out
		w = waker{Macs: []string{"02:00:00:00:00:01"}, Wired: true, Sleep: true}
	}
	return w
}

func tellWaking(v *visit, why string) {
	w := aboutWaking(hostOf(v.c.LocalAddr()))
	w.Why = why
	b, _ := json.Marshal(w)
	v.send(mWaker, b)
}

// canSleep is true for ordinary sleep. Newer laptops only have the kind where the network
// card decides for itself, and there's no telling whether they can be woken.
func canSleep() bool {
	var c [128]byte
	r, _, _ := pPwrCapabilities.Call(uintptr(unsafe.Pointer(&c[0])))
	return r&0xFF != 0 && c[5] != 0 // SystemS3
}

// sleep comes back when this PC wakes up, or straight away with the reason it can't.
func sleep() error {
	if extra != "" {
		time.Sleep(time.Second)
		return errors.New("this copy is only for trying things out")
	}
	if !canSleep() {
		return errors.New("it doesn't have ordinary sleep")
	}
	if err := mayShutDown(); err != nil {
		return err
	}
	if r, _, e := pSetSuspendState.Call(0, 0, 0); r&0xFF == 0 { // sleep, not hibernate; ask politely; stay wakeable
		return e
	}
	return nil
}

// mayShutDown switches on this program's right to put the PC to sleep, or off.
func mayShutDown() error {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		return err
	}
	defer tok.Close()
	p := windows.Tokenprivileges{PrivilegeCount: 1}
	if err := windows.LookupPrivilegeValue(nil, utf16("SeShutdownPrivilege"), &p.Privileges[0].Luid); err != nil {
		return err
	}
	p.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	return windows.AdjustTokenPrivileges(tok, false, &p, 0, nil, nil)
}

// readyToWake has Windows let each cable card wake this PC, and only when it's called by
// its number, so ordinary network chatter doesn't. It says how each one came out.
func readyToWake() map[string]string {
	const script = `$ErrorActionPreference='SilentlyContinue'
Get-NetAdapter -Physical | Where-Object { $_.NdisPhysicalMedium -eq 14 -or $_.NdisPhysicalMedium -eq 0 } | ForEach-Object {
 $n=$_.Name; $p=Get-NetAdapterPowerManagement -Name $n
 if ("$($p.WakeOnMagicPacket)" -eq 'Disabled') { Set-NetAdapterPowerManagement -Name $n -WakeOnMagicPacket Enabled }
 if ("$($p.WakeOnPattern)" -eq 'Enabled') { Set-NetAdapterPowerManagement -Name $n -WakeOnPattern Disabled }
 powercfg.exe /deviceenablewake "$($_.InterfaceDescription)" | Out-Null; $c=$LASTEXITCODE
 $p=Get-NetAdapterPowerManagement -Name $n
 "$($_.MacAddress)|$($p.WakeOnMagicPacket)|$c"
}`
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return nil
	}
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	c := exec.CommandContext(ctx, filepath.Join(sys, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	c.WaitDelay = time.Second
	out, err := c.Output()
	if err != nil {
		logf("getting ready to be woken: %v", err)
	}
	return readCards(string(out))
}

// nap puts this PC to sleep. It leaves a moment for the last messages to go.
func nap(v *visit) {
	logf("%s asked this PC to sleep", v.from)
	room.ask(v, false)
	time.Sleep(300 * time.Millisecond)
	if err := sleep(); err != nil {
		logf("sleep: %v", err)
		tellWaking(v, strings.TrimSpace(err.Error()))
		return
	}
	logf("awake again")
}

// wakeLine tells the person setting this PC up whether Wake will work.
func wakeLine(addrs []string) string {
	if len(addrs) == 0 {
		return ""
	}
	w := aboutWaking(addrs[0])
	switch {
	case !w.Sleep:
		return "The Sleep and Wake buttons won't work with this PC, because it doesn't have ordinary sleep. It stays awake instead."
	case len(w.Macs) == 0:
		return ""
	case !w.Wired:
		return "It's on Wi-Fi, where the Wake button often doesn't work. A cable is the way to be sure."
	case w.Card == "no":
		return "Its network card says it can't be woken, so the Wake button probably won't work."
	}
	return "It's on a cable and ready for the Wake button."
}

// shout sends one packet to everyone on a network.
func shout(from, to string, port int, b []byte) error {
	s, err := windows.Socket(windows.AF_INET, windows.SOCK_DGRAM, windows.IPPROTO_UDP)
	if err != nil {
		return err
	}
	defer windows.Closesocket(s)
	if err := windows.SetsockoptInt(s, windows.SOL_SOCKET, windows.SO_BROADCAST, 1); err != nil {
		return err
	}
	at := func(ip string, port int) *windows.SockaddrInet4 {
		a := &windows.SockaddrInet4{Port: port}
		copy(a.Addr[:], net.ParseIP(ip).To4()) // none means any
		return a
	}
	if err := windows.Bind(s, at(from, 0)); err != nil {
		return err
	}
	return windows.Sendto(s, b, 0, at(to, port))
}
