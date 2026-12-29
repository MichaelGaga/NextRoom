//go:build try

#import <Cocoa/Cocoa.h>

static void post(NSWindow *w, NSEventType t, NSPoint p) {
	[NSApp postEvent:[NSEvent mouseEventWithType:t location:p modifierFlags:0 timestamp:NSProcessInfo.processInfo.systemUptime windowNumber:w.windowNumber context:nil eventNumber:0 clickCount:1 pressure:1] atStart:NO];
}

void nrTry(int what, int a, int b, int c, const char *s) {
	NSWindow *w = nil;
	for (NSWindow *x in NSApp.windows) if ([x.title isEqual:@"Next Room"]) w = x;
	if (w.attachedSheet) w = w.attachedSheet;
	NSPoint p = NSMakePoint(a, w.contentView.bounds.size.height - b);
	NSTimeInterval now = NSProcessInfo.processInfo.systemUptime;
	switch (what) {
	case 1: post(w, NSEventTypeMouseMoved, p); post(w, NSEventTypeLeftMouseDown, p); post(w, NSEventTypeLeftMouseUp, p); break;
	case 2: post(w, NSEventTypeRightMouseDown, p); post(w, NSEventTypeRightMouseUp, p); break;
	case 3: { // number, held keys (1 Command, 2 Shift), letter
		NSUInteger f = (b & 1 ? NSEventModifierFlagCommand | 8 : 0) | (b & 2 ? NSEventModifierFlagShift | 2 : 0);
		NSString *l = c ? [NSString stringWithFormat:@"%c", c] : @"";
		if (f) [NSApp postEvent:[NSEvent keyEventWithType:NSEventTypeFlagsChanged location:p modifierFlags:f timestamp:now windowNumber:w.windowNumber context:nil characters:@"" charactersIgnoringModifiers:@"" isARepeat:NO keyCode:b & 1 ? 55 : 56] atStart:NO];
		for (int up = 0; up < 2; up++)
			[NSApp postEvent:[NSEvent keyEventWithType:up ? NSEventTypeKeyUp : NSEventTypeKeyDown location:p modifierFlags:f timestamp:now windowNumber:w.windowNumber context:nil characters:l charactersIgnoringModifiers:l isARepeat:NO keyCode:a] atStart:NO];
		if (f) [NSApp postEvent:[NSEvent keyEventWithType:NSEventTypeFlagsChanged location:p modifierFlags:0 timestamp:now windowNumber:w.windowNumber context:nil characters:@"" charactersIgnoringModifiers:@"" isARepeat:NO keyCode:b & 1 ? 55 : 56] atStart:NO];
		break;
	}
	case 4: [w setContentSize:NSMakeSize(a, b)]; break;
	case 5: [w.firstResponder tryToPerform:@selector(insertText:) with:@(s)]; break;
	case 6: {
		CGEventRef e = CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitLine, 1, a);
		[w.firstResponder scrollWheel:[NSEvent eventWithCGEvent:e]];
		CFRelease(e);
		break;
	}
	}
}

int nrTryPost(void) { return CGPreflightPostEventAccess(); }

char *nrTryWhere(void) {
	NSWindow *w = nil;
	for (NSWindow *x in NSApp.windows) if ([x.title isEqual:@"Next Room"]) w = x;
	NSString *s = [NSString stringWithFormat:@"window %@ screen %@ key %d active %d rules %lx front app %@ style %lx mouse %@", NSStringFromRect(w.frame), NSStringFromRect(w.screen.frame), w.isKeyWindow, NSApp.isActive,
		(unsigned long)NSApp.presentationOptions, NSWorkspace.sharedWorkspace.frontmostApplication.localizedName, (unsigned long)w.styleMask, NSStringFromPoint(NSEvent.mouseLocation)];
	return strdup(s.UTF8String);
}
