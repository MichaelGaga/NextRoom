package main

import "strings"

// A Mac keyboard's keys and what they are on a Windows one: its key number there, its place
// on the keyboard, and whether it's one of the extra ones.
type winKey struct{ vk, scan, ext int }

// Command works as Ctrl, so Command+C copies there too. The right Command is the Windows key.
var macKeys = map[int]winKey{
	0: {'A', 0x1E, 0}, 1: {'S', 0x1F, 0}, 2: {'D', 0x20, 0}, 3: {'F', 0x21, 0}, 4: {'H', 0x23, 0}, 5: {'G', 0x22, 0},
	6: {'Z', 0x2C, 0}, 7: {'X', 0x2D, 0}, 8: {'C', 0x2E, 0}, 9: {'V', 0x2F, 0}, 10: {0xE2, 0x56, 0}, 11: {'B', 0x30, 0},
	12: {'Q', 0x10, 0}, 13: {'W', 0x11, 0}, 14: {'E', 0x12, 0}, 15: {'R', 0x13, 0}, 16: {'Y', 0x15, 0}, 17: {'T', 0x14, 0},
	18: {'1', 0x02, 0}, 19: {'2', 0x03, 0}, 20: {'3', 0x04, 0}, 21: {'4', 0x05, 0}, 22: {'6', 0x07, 0}, 23: {'5', 0x06, 0},
	24: {0xBB, 0x0D, 0}, 25: {'9', 0x0A, 0}, 26: {'7', 0x08, 0}, 27: {0xBD, 0x0C, 0}, 28: {'8', 0x09, 0}, 29: {'0', 0x0B, 0},
	30: {0xDD, 0x1B, 0}, 31: {'O', 0x18, 0}, 32: {'U', 0x16, 0}, 33: {0xDB, 0x1A, 0}, 34: {'I', 0x17, 0}, 35: {'P', 0x19, 0},
	36: {0x0D, 0x1C, 0}, 37: {'L', 0x26, 0}, 38: {'J', 0x24, 0}, 39: {0xDE, 0x28, 0}, 40: {'K', 0x25, 0}, 41: {0xBA, 0x27, 0},
	42: {0xDC, 0x2B, 0}, 43: {0xBC, 0x33, 0}, 44: {0xBF, 0x35, 0}, 45: {'N', 0x31, 0}, 46: {'M', 0x32, 0}, 47: {0xBE, 0x34, 0},
	48: {0x09, 0x0F, 0}, 49: {0x20, 0x39, 0}, 50: {0xC0, 0x29, 0}, 51: {0x08, 0x0E, 0}, 53: {0x1B, 0x01, 0},
	54: {0x5B, 0x5B, 1}, 55: {0x11, 0x1D, 0}, 56: {0x10, 0x2A, 0}, 57: {0x14, 0x3A, 0}, 58: {0x12, 0x38, 0}, 59: {0x11, 0x1D, 0},
	60: {0x10, 0x36, 0}, 61: {0x12, 0x38, 1}, 62: {0x11, 0x1D, 1},
	65: {0x6E, 0x53, 0}, 67: {0x6A, 0x37, 0}, 69: {0x6B, 0x4E, 0}, 71: {0x90, 0x45, 1}, 75: {0x6F, 0x35, 1}, 76: {0x0D, 0x1C, 1},
	78: {0x6D, 0x4A, 0}, 81: {0xBB, 0x0D, 0}, 82: {0x60, 0x52, 0}, 83: {0x61, 0x4F, 0}, 84: {0x62, 0x50, 0}, 85: {0x63, 0x51, 0},
	86: {0x64, 0x4B, 0}, 87: {0x65, 0x4C, 0}, 88: {0x66, 0x4D, 0}, 89: {0x67, 0x47, 0}, 91: {0x68, 0x48, 0}, 92: {0x69, 0x49, 0},
	122: {0x70, 0x3B, 0}, 120: {0x71, 0x3C, 0}, 99: {0x72, 0x3D, 0}, 118: {0x73, 0x3E, 0}, 96: {0x74, 0x3F, 0}, 97: {0x75, 0x40, 0},
	98: {0x76, 0x41, 0}, 100: {0x77, 0x42, 0}, 101: {0x78, 0x43, 0}, 109: {0x79, 0x44, 0}, 103: {0x7A, 0x57, 0}, 111: {0x7B, 0x58, 0},
	105: {0x2C, 0x37, 1}, 107: {0x91, 0x46, 0}, 113: {0x13, 0x45, 0}, // F13 to F15 sit where Print Screen, Scroll Lock and Pause are
	114: {0x2D, 0x52, 1}, 115: {0x24, 0x47, 1}, 116: {0x21, 0x49, 1}, 117: {0x2E, 0x53, 1}, 119: {0x23, 0x4F, 1}, 121: {0x22, 0x51, 1},
	123: {0x25, 0x4B, 1}, 124: {0x27, 0x4D, 1}, 125: {0x28, 0x50, 1}, 126: {0x26, 0x48, 1},
}

// toMacKey is the other way round, for a Mac that's being controlled: Ctrl is Command there,
// the Windows key is Control and Alt is Option.
func toMacKey(vk, scan int, ext bool) (int, bool) {
	switch {
	case vk == 0x5B || vk == 0x5C:
		return 59, true
	case vk == 0x10 && scan == 0x36:
		return 60, true
	}
	c, ok := fromWin[[2]int{vk, b2int(ext)}]
	if !ok {
		c, ok = fromWin[[2]int{vk, b2int(!ext)}]
	}
	return c, ok
}

// switcher makes Alt+Tab the Mac's own Command+Tab, for as long as Alt is held.
type switcher struct {
	alt map[int]bool
	on  bool
}

// key gives the keys to press instead, each with whether it goes down.
func (s *switcher) key(code int, down bool) (l [][2]int) {
	if s.alt == nil {
		s.alt = map[int]bool{}
	}
	switch {
	case code == 58 || code == 61:
		if down {
			s.alt[code] = true
			if s.on {
				return nil
			}
			break
		}
		delete(s.alt, code)
		if s.on {
			if len(s.alt) > 0 {
				return nil
			}
			s.on = false
			return [][2]int{{55, 0}}
		}
	case code == 48 && down && !s.on && len(s.alt) > 0:
		s.on = true
		for c := range s.alt {
			l = append(l, [2]int{c, 0})
		}
		return append(l, [2]int{55, 1}, [2]int{48, 1})
	}
	return [][2]int{{code, b2int(down)}}
}

func b2int(b bool) int { return int(b2i(b)) }

var fromWin = func() map[[2]int]int {
	m := map[[2]int]int{}
	for c, k := range macKeys {
		at := [2]int{k.vk, k.ext}
		if old, ok := m[at]; !ok || c < old {
			m[at] = c
		}
	}
	m[[2]int{0x11, 1}] = 54 // the right Ctrl is the right Command
	return m
}()

// wifiCard finds which card is the wireless one in what networksetup says.
func wifiCard(s string) string {
	_, s, _ = strings.Cut(s, "Hardware Port: Wi-Fi\n")
	s, _, _ = strings.Cut(s, "\n")
	return strings.TrimPrefix(s, "Device: ")
}
