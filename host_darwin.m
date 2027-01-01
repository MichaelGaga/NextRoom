// This Mac being controlled: a copy of its screen and sound, and its mouse and keyboard.
#import <Cocoa/Cocoa.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <IOKit/hidsystem/IOHIDLib.h>
#import <IOKit/pwr_mgt/IOPMLib.h>
#include <pthread.h>
#include "_cgo_export.h"
#include "host_darwin.h"

// ---- What macOS lets this app do.

int nrhMay(void) { return (CGPreflightScreenCaptureAccess() ? 1 : 0) | (AXIsProcessTrusted() && CGPreflightPostEventAccess() ? 2 : 0); }

void nrhAskMay(int what) {
	static BOOL asked[3];
	BOOL first = !asked[what];
	asked[what] = YES;
	if (what == 1) {
		if (first && !CGPreflightScreenCaptureAccess()) CGRequestScreenCaptureAccess();
	} else if (first) {
		AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)@{(__bridge NSString *)kAXTrustedCheckOptionPrompt: @YES});
	}
	[NSWorkspace.sharedWorkspace openURL:[NSURL URLWithString:what == 1 ? @"x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture" : @"x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"]];
}

// ---- The screen and the sound. One stream serves everyone who's connected.

static pthread_mutex_t shotLock = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t shotNews = PTHREAD_COND_INITIALIZER;
static CVPixelBufferRef shot;
static unsigned shotNo;
static int shotUsers;
static NSString *shotTrouble;
static SCStream *stream;
static BOOL starting;
static unsigned streamGeneration;
static CFAbsoluteTime startedAt;

static void openStream(void);

@interface NRScreen : NSObject <SCStreamOutput, SCStreamDelegate>
@end
@implementation NRScreen
- (void)stream:(SCStream *)s didOutputSampleBuffer:(CMSampleBufferRef)b ofType:(SCStreamOutputType)t {
	if (t == SCStreamOutputTypeAudio) {
		size_t need = 0;
		CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(b, &need, NULL, 0, NULL, NULL, 0, NULL);
		AudioBufferList *l = need ? malloc(need) : NULL;
		CMBlockBufferRef keep = NULL;
		if (l && !CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(b, NULL, l, need, NULL, NULL, 0, &keep) && l->mNumberBuffers) {
			UInt32 n = l->mBuffers[0].mNumberChannels, per = n ? n : 1;
			int frames = (int)(l->mBuffers[0].mDataByteSize / sizeof(float) / per);
			float *left = l->mBuffers[0].mData, *right = l->mNumberBuffers > 1 ? l->mBuffers[1].mData : left + (per > 1);
			int16_t *out = malloc(frames * 4 + 4);
			for (int i = 0; i < frames; i++) {
				out[2 * i] = (int16_t)(fmaxf(-1, fminf(1, left[i * per])) * 32767);
				out[2 * i + 1] = (int16_t)(fmaxf(-1, fminf(1, right[i * per])) * 32767);
			}
			goHeard(out, frames);
			free(out);
		}
		if (keep) CFRelease(keep);
		free(l);
		return;
	}
	NSArray *info = (__bridge NSArray *)CMSampleBufferGetSampleAttachmentsArray(b, false);
	if ([info.firstObject[SCStreamFrameInfoStatus] integerValue] != SCFrameStatusComplete) return;
	CVPixelBufferRef p = CMSampleBufferGetImageBuffer(b);
	if (!p) return;
	CVPixelBufferRetain(p);
	pthread_mutex_lock(&shotLock);
	if (s != stream) {
		pthread_mutex_unlock(&shotLock);
		CVPixelBufferRelease(p);
		return;
	}
	CVPixelBufferRef old = shot;
	shot = p;
	shotNo++;
	shotTrouble = nil;
	pthread_cond_broadcast(&shotNews);
	pthread_mutex_unlock(&shotLock);
	if (old) CVPixelBufferRelease(old);
}
- (void)stream:(SCStream *)s didStopWithError:(NSError *)e {
	pthread_mutex_lock(&shotLock);
	if (s == stream) {
		stream = nil;
		shotTrouble = e.localizedDescription;
	}
	pthread_mutex_unlock(&shotLock);
}
@end

static NRScreen *taker;
static dispatch_queue_t takerQueue;

static void openStream(void) { // with the lock held
	if (stream || starting || !shotUsers || CFAbsoluteTimeGetCurrent() - startedAt < 1.5) return;
	starting = YES;
	unsigned generation = streamGeneration;
	startedAt = CFAbsoluteTimeGetCurrent();
	[SCShareableContent getShareableContentExcludingDesktopWindows:NO onScreenWindowsOnly:YES completionHandler:^(SCShareableContent *c, NSError *e) {
		SCDisplay *d = nil;
		for (SCDisplay *x in c.displays) if (x.displayID == CGMainDisplayID()) d = x;
		SCStream *s = nil;
		if (d) {
			// Points, not pixels: a Retina screen has four pixels to each, and they'd only be made smaller again.
			CGSize z = CGDisplayBounds(d.displayID).size;
			SCStreamConfiguration *k = [SCStreamConfiguration new];
			k.width = z.width;
			k.height = z.height;
			k.pixelFormat = kCVPixelFormatType_32BGRA;
			k.colorSpaceName = kCGColorSpaceSRGB;
			k.minimumFrameInterval = CMTimeMake(1, 60);
			k.queueDepth = 5;
			k.showsCursor = NO;
			k.capturesAudio = YES;
			k.sampleRate = 48000;
			k.channelCount = 2;
			k.excludesCurrentProcessAudio = YES;
			s = [[SCStream alloc] initWithFilter:[[SCContentFilter alloc] initWithDisplay:d excludingWindows:@[]] configuration:k delegate:taker];
			NSError *x = nil;
			if (![s addStreamOutput:taker type:SCStreamOutputTypeScreen sampleHandlerQueue:takerQueue error:&x] || ![s addStreamOutput:taker type:SCStreamOutputTypeAudio sampleHandlerQueue:takerQueue error:&x]) { e = x; s = nil; }
		}
		pthread_mutex_lock(&shotLock);
		if (generation != streamGeneration) {
			pthread_mutex_unlock(&shotLock);
			return;
		}
		starting = NO;
		if (!s || !shotUsers) {
			if (!s) shotTrouble = e ? e.localizedDescription : @"it has no screen";
			pthread_mutex_unlock(&shotLock);
			return;
		}
		stream = s;
		pthread_mutex_unlock(&shotLock);
		[s startCaptureWithCompletionHandler:^(NSError *e) {
			if (!e) return;
			pthread_mutex_lock(&shotLock);
			if (stream == s) {
				stream = nil;
				shotTrouble = e.localizedDescription;
			}
			pthread_mutex_unlock(&shotLock);
		}];
	}];
}

static void closeStream(void) { // with the lock held
	streamGeneration++;
	starting = NO;
	if (shot) CVPixelBufferRelease(shot);
	shot = NULL;
	shotTrouble = nil;
	SCStream *s = stream;
	stream = nil;
	startedAt = 0;
	[s stopCaptureWithCompletionHandler:^(NSError *e) {}];
}

void nrhShotUse(int on) {
	pthread_mutex_lock(&shotLock);
	if (!taker) {
		taker = [NRScreen new];
		takerQueue = dispatch_queue_create("screen", DISPATCH_QUEUE_SERIAL);
		dispatch_async(dispatch_get_main_queue(), ^{
			// A display can wake without a change in screen geometry. Discard
			// any pending enumeration made while the display was asleep.
			void (^refresh)(NSNotification *) = ^(NSNotification *n) {
				pthread_mutex_lock(&shotLock);
				closeStream();
				openStream();
				pthread_mutex_unlock(&shotLock);
			};
			[NSNotificationCenter.defaultCenter addObserverForName:NSApplicationDidChangeScreenParametersNotification object:nil queue:nil usingBlock:refresh];
			[NSWorkspace.sharedWorkspace.notificationCenter addObserverForName:NSWorkspaceScreensDidWakeNotification object:nil queue:nil usingBlock:refresh];
		});
	}
	shotUsers += on ? 1 : -1;
	if (shotUsers) openStream();
	else closeStream();
	pthread_mutex_unlock(&shotLock);
}

unsigned nrhShotWait(unsigned seen, int ms) {
	struct timespec t = {ms / 1000, (long)(ms % 1000) * 1000000};
	pthread_mutex_lock(&shotLock);
	if (shotNo == seen) {
		openStream();
		pthread_cond_timedwait_relative_np(&shotNews, &shotLock, &t);
	}
	unsigned n = shotNo;
	pthread_mutex_unlock(&shotLock);
	return n;
}

int nrhShotCopy(void *to, int room, int *w, int *h, unsigned *no) {
	pthread_mutex_lock(&shotLock);
	openStream();
	CVPixelBufferRef p = shot;
	if (p) CVPixelBufferRetain(p);
	*no = shotNo;
	pthread_mutex_unlock(&shotLock);
	if (!p) return 0;
	*w = (int)CVPixelBufferGetWidth(p);
	*h = (int)CVPixelBufferGetHeight(p);
	int need = *w * *h * 4;
	if (room >= need && !CVPixelBufferLockBaseAddress(p, kCVPixelBufferLock_ReadOnly)) {
		size_t row = CVPixelBufferGetBytesPerRow(p);
		const char *from = CVPixelBufferGetBaseAddress(p);
		if (row == *w * 4) memcpy(to, from, need);
		else for (int y = 0; y < *h; y++) memcpy((char *)to + (size_t)y * *w * 4, from + y * row, *w * 4);
		CVPixelBufferUnlockBaseAddress(p, kCVPixelBufferLock_ReadOnly);
	}
	CVPixelBufferRelease(p);
	return need;
}

char *nrhShotTrouble(void) {
	pthread_mutex_lock(&shotLock);
	char *s = shotTrouble ? strdup(shotTrouble.UTF8String) : NULL;
	pthread_mutex_unlock(&shotLock);
	return s;
}

int nrhLocked(void) {
	CFDictionaryRef d = CGSessionCopyCurrentDictionary();
	if (!d) return 1;
	int l = [((__bridge NSDictionary *)d)[@"CGSSessionScreenIsLocked"] boolValue];
	CFRelease(d);
	return l;
}

// ---- The mouse and the keyboard.

static _Atomic int shape = 1;

static void lookAtPointer(void) { // on the main thread
	NSCursor *c = NSCursor.currentSystemCursor;
	if (!c) { shape = 1; return; }
	static NSArray<NSCursor *> *known;
	static const int code[] = {1, 2, 3, 6, 9, 9, 9, 10, 10, 10, 11, 11, 12};
	if (!known) known = @[NSCursor.arrowCursor, NSCursor.IBeamCursor, NSCursor.pointingHandCursor, NSCursor.crosshairCursor,
		NSCursor.resizeLeftRightCursor, NSCursor.resizeLeftCursor, NSCursor.resizeRightCursor, NSCursor.resizeUpDownCursor, NSCursor.resizeUpCursor, NSCursor.resizeDownCursor,
		NSCursor.openHandCursor, NSCursor.closedHandCursor, NSCursor.operationNotAllowedCursor];
	int is = 1;
	for (NSUInteger i = 0; i < known.count; i++)
		if (NSEqualPoints(known[i].hotSpot, c.hotSpot) && NSEqualSizes(known[i].image.size, c.image.size)) { is = code[i]; break; }
	shape = is;
}

int nrhPointer(int *x, int *y) {
	CGEventRef e = CGEventCreate(NULL);
	CGPoint p = CGEventGetLocation(e);
	CFRelease(e);
	CGRect r = CGDisplayBounds(CGMainDisplayID());
	*x = (int)(fmax(0, fmin(1, (p.x - r.origin.x) / fmax(1, r.size.width - 1))) * 65535);
	*y = (int)(fmax(0, fmin(1, (p.y - r.origin.y) / fmax(1, r.size.height - 1))) * 65535);
	static _Atomic int asked;
	static _Atomic double last;
	double now = CFAbsoluteTimeGetCurrent();
	if (!asked && now - last > 0.08) {
		asked = 1;
		last = now;
		dispatch_async(dispatch_get_main_queue(), ^{ lookAtPointer(); asked = 0; });
	}
	return shape;
}

static CGEventSourceRef hands(void) {
	static CGEventSourceRef s;
	static dispatch_once_t once;
	dispatch_once(&once, ^{
		s = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
		CGEventSourceSetLocalEventsSuppressionInterval(s, 0);
	});
	return s;
}

static pthread_mutex_t handLock = PTHREAD_MUTEX_INITIALIZER;
static CGPoint at, pressedAt;
static int down[3], clicks;
static double pressedWhen;
static CGEventFlags flags;

static const CGEventType downs[] = {kCGEventLeftMouseDown, kCGEventRightMouseDown, kCGEventOtherMouseDown};
static const CGEventType ups[] = {kCGEventLeftMouseUp, kCGEventRightMouseUp, kCGEventOtherMouseUp};
static const CGEventType drags[] = {kCGEventLeftMouseDragged, kCGEventRightMouseDragged, kCGEventOtherMouseDragged};
static const CGMouseButton names[] = {kCGMouseButtonLeft, kCGMouseButtonRight, kCGMouseButtonCenter};

static CGPoint before; // where the last event was

static void postMouse(CGEventType t, int b, int count) {
	CGEventRef e = CGEventCreateMouseEvent(hands(), t, at, names[b]);
	CGEventSetIntegerValueField(e, kCGMouseEventDeltaX, lround(at.x - before.x));
	CGEventSetIntegerValueField(e, kCGMouseEventDeltaY, lround(at.y - before.y));
	before = at;
	if (count) CGEventSetIntegerValueField(e, kCGMouseEventClickState, count);
	CGEventSetFlags(e, flags);
	CGEventPost(kCGHIDEventTap, e);
	CFRelease(e);
}

void nrhMove(int x, int y) {
	CGRect r = CGDisplayBounds(CGMainDisplayID());
	pthread_mutex_lock(&handLock);
	at = CGPointMake(r.origin.x + x / 65535.0 * (r.size.width - 1), r.origin.y + y / 65535.0 * (r.size.height - 1));
	int b = down[0] ? 0 : down[1] ? 1 : down[2] ? 2 : -1;
	// A move to where it is already would turn every click into a drag.
	if (b < 0 || fabs(at.x - before.x) >= 0.5 || fabs(at.y - before.y) >= 0.5) postMouse(b < 0 ? kCGEventMouseMoved : drags[b], b < 0 ? 0 : b, b < 0 ? 0 : clicks);
	pthread_mutex_unlock(&handLock);
}

void nrhButton(int b, int on) {
	pthread_mutex_lock(&handLock);
	if (on) {
		double now = CFAbsoluteTimeGetCurrent();
		BOOL again = now - pressedWhen < NSEvent.doubleClickInterval && fabs(at.x - pressedAt.x) < 4 && fabs(at.y - pressedAt.y) < 4;
		clicks = again ? clicks + 1 : 1;
		pressedWhen = now;
		pressedAt = at;
	}
	down[b] = on;
	postMouse(on ? downs[b] : ups[b], b, clicks);
	pthread_mutex_unlock(&handLock);
}

void nrhWheel(int n) {
	pthread_mutex_lock(&handLock);
	CGEventRef e = CGEventCreateScrollWheelEvent(hands(), kCGScrollEventUnitPixel, 1, n / 2);
	CGEventSetFlags(e, flags);
	CGEventPost(kCGHIDEventTap, e);
	CFRelease(e);
	pthread_mutex_unlock(&handLock);
}

void nrhKey(int code, int on) {
	CGEventFlags mine = 0;
	switch (code) {
	case 54: case 55: mine = kCGEventFlagMaskCommand; break;
	case 56: case 60: mine = kCGEventFlagMaskShift; break;
	case 58: case 61: mine = kCGEventFlagMaskAlternate; break;
	case 59: case 62: mine = kCGEventFlagMaskControl; break;
	}
	const CGEventFlags all = kCGEventFlagMaskCommand | kCGEventFlagMaskShift | kCGEventFlagMaskAlternate | kCGEventFlagMaskControl;
	pthread_mutex_lock(&handLock);
	if (on) flags |= mine;
	else flags &= ~mine;
	CGEventRef e = CGEventCreateKeyboardEvent(hands(), code, on);
	CGEventSetFlags(e, (CGEventGetFlags(e) & ~all) | flags); // keeps what arrows and F keys come with
	CGEventPost(kCGHIDEventTap, e);
	CFRelease(e);
	pthread_mutex_unlock(&handLock);
}

void nrhCaps(void) {
	io_service_t s = IOServiceGetMatchingService(kIOMainPortDefault, IOServiceMatching(kIOHIDSystemClass));
	io_connect_t c = 0;
	if (!IOServiceOpen(s, mach_task_self(), kIOHIDParamConnectType, &c)) {
		bool on = false;
		IOHIDGetModifierLockState(c, 1 /* caps lock */, &on);
		IOHIDSetModifierLockState(c, 1 /* caps lock */, !on);
		IOServiceClose(c);
	}
	IOObjectRelease(s);
}

// ---- The screen black, staying awake, sleep and so on.

void nrhDark(int on) { // the copy is taken before this, so it still shows everything
	static id watch;
	if (on) {
		CGDirectDisplayID l[16];
		uint32_t n = 0;
		CGGetActiveDisplayList(16, l, &n);
		CGGammaValue none[2] = {0, 0};
		for (uint32_t i = 0; i < n; i++) CGSetDisplayTransferByTable(l[i], 2, none, none, none);
	} else CGDisplayRestoreColorSyncSettings();
	dispatch_async(dispatch_get_main_queue(), ^{
		if (watch) [NSEvent removeMonitor:watch];
		watch = nil;
		if (!on) return;
		pid_t me = getpid();
		watch = [NSEvent addGlobalMonitorForEventsMatchingMask:NSEventMaskLeftMouseDown | NSEventMaskRightMouseDown | NSEventMaskKeyDown handler:^(NSEvent *e) {
			if (e.CGEvent && CGEventGetIntegerValueField(e.CGEvent, kCGEventSourceUnixProcessID) != me) goTouched();
		}];
	});
}

void nrhAwake(int full) { // the Mac stays awake while it can be controlled, its screen only while it is
	static IOPMAssertionID system, screen, user;
	if (!system) IOPMAssertionCreateWithName(kIOPMAssertionTypePreventUserIdleSystemSleep, kIOPMAssertionLevelOn, CFSTR("Next Room: this Mac can be controlled"), &system);
	if (full && !screen) {
		IOPMAssertionDeclareUserActivity(CFSTR("Next Room: someone is controlling this Mac"), kIOPMUserActiveRemote, &user);
		IOPMAssertionCreateWithName(kIOPMAssertionTypePreventUserIdleDisplaySleep, kIOPMAssertionLevelOn, CFSTR("Next Room: someone is controlling this Mac"), &screen);
	} else if (full <= 0 && screen) {
		IOPMAssertionRelease(screen);
		screen = 0;
	}
	if (full < 0 && system) {
		IOPMAssertionRelease(system);
		system = 0;
	}
}

int nrhPower(int again) {
	static const OSType boss = 'lgnw';
	(void)boss;
	NSAppleEventDescriptor *to = [NSAppleEventDescriptor descriptorWithBundleIdentifier:@"com.apple.loginwindow"];
	NSAppleEventDescriptor *e = [NSAppleEventDescriptor appleEventWithEventClass:kCoreEventClass eventID:again ? kAERestart : kAEShutDown targetDescriptor:to returnID:kAutoGenerateReturnID transactionID:kAnyTransactionID];
	NSError *x = nil;
	[e sendEventWithOptions:NSAppleEventSendWaitForReply | NSAppleEventSendCanInteract timeout:60 error:&x];
	return (int)x.code;
}

// ---- The two small windows whoever sits at this Mac sees.

@interface NRNote : NSPanel
@end
@implementation NRNote
- (BOOL)canBecomeKeyWindow { return NO; }
- (void)stop:(id)s { goStopThem(); }
- (void)yes:(id)s { goAllowed(1); }
- (void)no:(id)s { goAllowed(2); }
@end

static NRNote *note(NSRect r, NSColor *c) {
	NRNote *p = [[NRNote alloc] initWithContentRect:r styleMask:NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel backing:NSBackingStoreBuffered defer:NO];
	p.level = NSStatusWindowLevel;
	p.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces | NSWindowCollectionBehaviorFullScreenAuxiliary | NSWindowCollectionBehaviorStationary;
	p.releasedWhenClosed = NO;
	p.hidesOnDeactivate = NO;
	p.backgroundColor = c;
	p.appearance = [NSAppearance appearanceNamed:NSAppearanceNameAqua];
	return p;
}

static NSTextField *words(NSString *s, NSRect r, CGFloat size, NSFontWeight w) {
	NSTextField *t = [NSTextField wrappingLabelWithString:s];
	t.font = [NSFont systemFontOfSize:size weight:w];
	t.textColor = [NSColor colorWithSRGBRed:0.08 green:0.086 blue:0.1 alpha:1];
	t.frame = r;
	t.selectable = NO;
	return t;
}

static NSColor *orange(void) { return [NSColor colorWithSRGBRed:1 green:0.541 blue:0.239 alpha:1]; }

// The bar that says who's here, or the line it shrinks to. notice.go decides which and where.
@interface NRBar : NSView
@property CGFloat grip; // where along the bar it's being held, or -1
@property NSButton *stop;
@end
@implementation NRBar
- (BOOL)acceptsFirstMouse:(NSEvent *)e { return YES; }
- (NSView *)hitTest:(NSPoint)p { NSView *v = [super hitTest:p]; return v == self.stop ? v : v ? self : nil; }
- (void)mouseDown:(NSEvent *)e { if (!self.stop.hidden) self.grip = NSEvent.mouseLocation.x - self.window.frame.origin.x; }
- (void)mouseDragged:(NSEvent *)e {
	if (self.grip < 0) return;
	NSRect s = NSScreen.screens.firstObject.frame;
	NSPoint p = NSEvent.mouseLocation;
	goNoticeDrag(s.size.width, s.size.height, self.window.frame.size.width, p.x - s.origin.x - self.grip, NSMaxY(s) - p.y);
}
- (void)mouseUp:(NSEvent *)e { if (self.grip >= 0) { self.grip = -1; goNoticeSave(); } }
@end

void nrhPill(const char *who) {
	NSString *s = who ? @(who) : nil;
	dispatch_async(dispatch_get_main_queue(), ^{
		static NRNote *p;
		static NSTimer *watch;
		[watch invalidate];
		watch = nil;
		[p close];
		p = nil;
		if (!s) return;
		CGFloat w = ceil([s sizeWithAttributes:@{NSFontAttributeName: [NSFont systemFontOfSize:13 weight:NSFontWeightSemibold]}].width) + 10;
		w = fmin(w, 600);
		const NSSize whole = NSMakeSize(w + 88, 30), line = NSMakeSize(120, 5);
		p = note(NSMakeRect(0, 0, whole.width, whole.height), orange());
		NRBar *b = [[NRBar alloc] initWithFrame:NSMakeRect(0, 0, whole.width, whole.height)];
		b.grip = -1;
		p.contentView = b;
		NSTextField *t = words(s, NSMakeRect(12, 6, w, 18), 13, NSFontWeightSemibold);
		t.maximumNumberOfLines = 1;
		t.lineBreakMode = NSLineBreakByTruncatingTail;
		[b addSubview:t];
		b.stop = [NSButton buttonWithTitle:@"Stop" target:p action:@selector(stop:)];
		b.stop.controlSize = NSControlSizeSmall;
		b.stop.frame = NSMakeRect(w + 18, 4, 62, 22);
		[b addSubview:b.stop];
		NRNote *n = p;
		void (^put)(void) = ^{
			NSScreen *on = NSScreen.screens.firstObject;
			NSRect f = on.frame;
			CGFloat top = 0; // a camera in the screen would hide it
			if (@available(macOS 12.0, *)) top = on.safeAreaInsets.top;
			int out = goNoticeOut();
			NSSize z = out ? whole : line;
			int x, y;
			goNoticePlace(f.size.width, f.size.height, z.width, z.height, &x, &y);
			if (y == 0) y = top;
			NSRect r = NSMakeRect(f.origin.x + x, NSMaxY(f) - y - z.height, z.width, z.height);
			t.hidden = b.stop.hidden = !out;
			if (!NSEqualRects(n.frame, r)) [n setFrame:r display:YES];
		};
		put();
		[p orderFrontRegardless];
		watch = [NSTimer timerWithTimeInterval:0.05 repeats:YES block:^(NSTimer *_) {
			goNoticeStep(NSPointInRect(NSEvent.mouseLocation, NSInsetRect(n.frame, -1, -1)) || b.grip >= 0, NSEvent.pressedMouseButtons != 0);
			put();
		}];
		[NSRunLoop.mainRunLoop addTimer:watch forMode:NSRunLoopCommonModes];
	});
}

void nrhAllow(const char *text) {
	NSString *s = text ? @(text) : nil;
	dispatch_async(dispatch_get_main_queue(), ^{
		static NRNote *p;
		[p close];
		p = nil;
		if (!s) return;
		NSArray<NSString *> *l = [s componentsSeparatedByString:@"\n"]; // the question, the number, the rest
		NSRect f = NSScreen.screens.firstObject.visibleFrame;
		p = note(NSMakeRect(NSMidX(f) - 260, NSMidY(f) - 150, 520, 330), NSColor.whiteColor);
		[p.contentView addSubview:words(l[0], NSMakeRect(28, 236, 464, 70), 24, NSFontWeightBold)];
		NSTextField *n = words(l[1], NSMakeRect(28, 148, 464, 76), 60, NSFontWeightBold);
		n.alignment = NSTextAlignmentCenter;
		[p.contentView addSubview:n];
		[p.contentView addSubview:words(l[2], NSMakeRect(28, 80, 464, 60), 15, NSFontWeightRegular)];
		NSButton *y = [NSButton buttonWithTitle:@"Allow" target:p action:@selector(yes:)], *o = [NSButton buttonWithTitle:@"Don't allow" target:p action:@selector(no:)];
		y.controlSize = o.controlSize = NSControlSizeLarge;
		y.frame = NSMakeRect(24, 24, 150, 40);
		o.frame = NSMakeRect(182, 24, 150, 40);
		[p.contentView addSubview:y];
		[p.contentView addSubview:o];
		[p orderFrontRegardless];
	});
}
