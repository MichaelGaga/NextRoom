// The Mac window. It draws what macapp.go says and passes on what the person does.
#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>
#import <Metal/Metal.h>
#import <QuartzCore/QuartzCore.h>
#import <AudioToolbox/AudioToolbox.h>
#import <GameController/GameController.h>
#import <CoreHaptics/CoreHaptics.h>
#include "mac_darwin.h"
#include "_cgo_export.h"

enum { idBig = 132 }; // bBig in macapp.go; a test checks it

static NSColor *colour(NSInteger c) {
	return [NSColor colorWithSRGBRed:(c >> 16 & 255) / 255.0 green:(c >> 8 & 255) / 255.0 blue:(c & 255) / 255.0 alpha:1];
}
static NSInteger num(NSDictionary *d, NSString *k) { return [d[k] integerValue]; }
static NSString *str(NSDictionary *d, NSString *k) { return d[k] ?: @""; }
static NSRect place(NSDictionary *d) { return NSMakeRect(num(d, @"X"), num(d, @"Y"), num(d, @"W"), num(d, @"H")); }
static NSFont *font(NSInteger size, NSInteger bold) {
	return [NSFont systemFontOfSize:size weight:bold >= 700 ? NSFontWeightBold : bold >= 600 ? NSFontWeightSemibold : NSFontWeightRegular];
}
static NSDictionary *look(NSInteger size, NSInteger bold, NSColor *ink, BOOL mid, BOOL one) {
	NSMutableParagraphStyle *p = [NSMutableParagraphStyle new];
	p.alignment = mid ? NSTextAlignmentCenter : NSTextAlignmentLeft;
	p.lineBreakMode = one ? NSLineBreakByTruncatingTail : NSLineBreakByWordWrapping;
	return @{NSFontAttributeName: font(size, bold), NSForegroundColorAttributeName: ink, NSParagraphStyleAttributeName: p};
}

// ---- Drawing the pictures with the graphics card.

static id<MTLDevice> gpu;
static id<MTLCommandQueue> gpuQueue;
static id<MTLRenderPipelineState> gpuPipe;
static NSMutableDictionary<NSNumber *, id<MTLTexture>> *pictures;

static NSString *const shader = @"#include <metal_stdlib>\n"
"using namespace metal;\n"
"struct P { float4 at [[position]]; float2 uv; };\n"
"vertex P corner(uint i [[vertex_id]]) { float2 c = float2(i & 1, i >> 1); return {float4(c.x * 2 - 1, 1 - c.y * 2, 0, 1), c}; }\n"
"fragment float4 dot(P p [[stage_in]], texture2d<float> t [[texture(0)]]) {\n"
"  constexpr sampler s(filter::linear, address::clamp_to_edge);\n"
"  float2 dx = dfdx(p.uv), dy = dfdy(p.uv);\n"
"  float2 size = float2(t.get_width(), t.get_height());\n"
"  if (max(length(dx * size), length(dy * size)) < 1.01) return float4(t.sample(s, p.uv).rgb, 1);\n"
"  float3 c = 0;\n" // smaller than it is: look at sixteen places so thin lines stay
"  for (int y = 0; y < 4; y++) for (int x = 0; x < 4; x++)\n"
"    c += t.sample(s, p.uv + dx * ((x + 0.5) / 4 - 0.5) + dy * ((y + 0.5) / 4 - 0.5)).rgb;\n"
"  return float4(c / 16, 1);\n"
"}\n";

static void startGPU(void) {
	pictures = [NSMutableDictionary new];
	gpu = MTLCreateSystemDefaultDevice();
	if (!gpu) return;
	NSError *e = nil;
	id<MTLLibrary> lib = [gpu newLibraryWithSource:shader options:nil error:&e];
	MTLRenderPipelineDescriptor *d = [MTLRenderPipelineDescriptor new];
	d.vertexFunction = [lib newFunctionWithName:@"corner"];
	d.fragmentFunction = [lib newFunctionWithName:@"dot"];
	d.colorAttachments[0].pixelFormat = MTLPixelFormatBGRA8Unorm;
	gpuPipe = [gpu newRenderPipelineStateWithDescriptor:d error:&e];
	gpuQueue = [gpu newCommandQueue];
	if (e) NSLog(@"Next Room graphics: %@", e);
}

// ---- The views.

@interface NRPicture : NSView
@property NSInteger slot, number;
@property NSInteger shape;
@property BOOL waiting;
@end

static double wheelLeft;

@implementation NRPicture
- (instancetype)initWithFrame:(NSRect)f {
	self = [super initWithFrame:f];
	self.wantsLayer = YES;
	return self;
}
- (CALayer *)makeBackingLayer {
	CAMetalLayer *l = [CAMetalLayer layer];
	l.device = gpu;
	l.pixelFormat = MTLPixelFormatBGRA8Unorm;
	l.framebufferOnly = YES;
	l.displaySyncEnabled = NO; // the window server keeps it tidy, so waiting here only adds delay
	l.opaque = YES;
	l.backgroundColor = colour(0x14161A).CGColor;
	return l;
}
- (BOOL)isFlipped { return YES; }
- (BOOL)isOpaque { return YES; }
- (void)setFrameSize:(NSSize)s { [super setFrameSize:s]; [self soon]; }
- (void)viewDidChangeBackingProperties { [super viewDidChangeBackingProperties]; [self soon]; }
- (void)viewDidMoveToWindow { [super viewDidMoveToWindow]; [self soon]; }
- (void)soon {
	if (self.waiting) return;
	self.waiting = YES;
	dispatch_async(dispatch_get_main_queue(), ^{ self.waiting = NO; [self paint]; });
}
- (void)paint {
	id<MTLTexture> t = pictures[@(self.slot)];
	CAMetalLayer *l = (CAMetalLayer *)self.layer;
	if (!t || !gpuPipe || !self.window || self.bounds.size.width < 1 || self.bounds.size.height < 1) return;
	CGFloat k = self.window.backingScaleFactor;
	l.contentsScale = k;
	CGSize s = CGSizeMake(round(self.bounds.size.width * k), round(self.bounds.size.height * k));
	if (!CGSizeEqualToSize(l.drawableSize, s)) l.drawableSize = s;
	id<CAMetalDrawable> to = [l nextDrawable];
	if (!to) return;
	MTLRenderPassDescriptor *p = [MTLRenderPassDescriptor renderPassDescriptor];
	p.colorAttachments[0].texture = to.texture;
	p.colorAttachments[0].loadAction = MTLLoadActionDontCare;
	p.colorAttachments[0].storeAction = MTLStoreActionStore;
	id<MTLCommandBuffer> b = [gpuQueue commandBuffer];
	id<MTLRenderCommandEncoder> e = [b renderCommandEncoderWithDescriptor:p];
	[e setRenderPipelineState:gpuPipe];
	[e setFragmentTexture:t atIndex:0];
	[e drawPrimitives:MTLPrimitiveTypeTriangleStrip vertexStart:0 vertexCount:4];
	[e endEncoding];
	[b presentDrawable:to];
	[b commit];
}

- (BOOL)big { return self.number == idBig; }
- (BOOL)acceptsFirstResponder { return self.big; }
- (BOOL)acceptsFirstMouse:(NSEvent *)e { return NO; }
- (NSView *)hitTest:(NSPoint)p { return self.big ? [super hitTest:p] : nil; }

- (void)updateTrackingAreas {
	[super updateTrackingAreas];
	for (NSTrackingArea *a in self.trackingAreas.copy) [self removeTrackingArea:a];
	if (self.big)
		[self addTrackingArea:[[NSTrackingArea alloc] initWithRect:NSZeroRect options:NSTrackingMouseMoved | NSTrackingActiveInKeyWindow | NSTrackingInVisibleRect owner:self userInfo:nil]];
}
- (NSCursor *)theirs {
	switch (self.shape) { // the order is in win_windows.go
	case 2: return NSCursor.IBeamCursor;
	case 3: return NSCursor.pointingHandCursor;
	case 6: return NSCursor.crosshairCursor;
	case 9: return NSCursor.resizeLeftRightCursor;
	case 10: return NSCursor.resizeUpDownCursor;
	case 11: return NSCursor.openHandCursor;
	case 12: return NSCursor.operationNotAllowedCursor;
	case 7: case 8: {
		NSString *n = self.shape == 7 ? @"_windowResizeNorthWestSouthEastCursor" : @"_windowResizeNorthEastSouthWestCursor";
		SEL s = NSSelectorFromString(n);
		if ([NSCursor respondsToSelector:s]) {
			NSCursor *(*get)(id, SEL) = (void *)[NSCursor methodForSelector:s];
			NSCursor *c = get(NSCursor.class, s);
			if (c) return c;
		}
		return NSCursor.crosshairCursor;
	}
	}
	return NSCursor.arrowCursor;
}
- (void)resetCursorRects { if (self.big) [self addCursorRect:self.bounds cursor:[self theirs]]; }

- (void)tell:(NSEvent *)e button:(int)n down:(int)down {
	NSPoint p = [self convertPoint:e.locationInWindow fromView:nil];
	NSSize s = self.bounds.size;
	goMouse((int)floor(p.x * 65536 / s.width), (int)floor(p.y * 65536 / s.height), n, down);
}
- (void)mouseMoved:(NSEvent *)e {
	if (NSPointInRect([self convertPoint:e.locationInWindow fromView:nil], self.bounds)) [self tell:e button:-1 down:0];
}
- (void)mouseDragged:(NSEvent *)e { [self tell:e button:-1 down:0]; }
- (void)rightMouseDragged:(NSEvent *)e { [self tell:e button:-1 down:0]; }
- (void)otherMouseDragged:(NSEvent *)e { [self tell:e button:-1 down:0]; }
- (void)mouseDown:(NSEvent *)e { [self.window makeFirstResponder:self]; [self tell:e button:0 down:1]; }
- (void)mouseUp:(NSEvent *)e { [self tell:e button:0 down:0]; }
- (void)rightMouseDown:(NSEvent *)e { [self.window makeFirstResponder:self]; [self tell:e button:1 down:1]; }
- (void)rightMouseUp:(NSEvent *)e { [self tell:e button:1 down:0]; }
- (void)otherMouseDown:(NSEvent *)e { if (e.buttonNumber == 2) [self tell:e button:2 down:1]; }
- (void)otherMouseUp:(NSEvent *)e { if (e.buttonNumber == 2) [self tell:e button:2 down:0]; }
- (void)scrollWheel:(NSEvent *)e {
	double d = e.scrollingDeltaY * (e.hasPreciseScrollingDeltas ? 3 : 40);
	if (!e.hasPreciseScrollingDeltas && d != 0 && fabs(d) < 40) d = d > 0 ? 40 : -40; // a slow turn still counts
	wheelLeft += d;
	int n = (int)wheelLeft;
	wheelLeft -= n;
	if (n) goWheel(n);
}
- (void)keyDown:(NSEvent *)e { goKey(e.keyCode, 1); }
- (void)keyUp:(NSEvent *)e { goKey(e.keyCode, 0); }
- (void)flagsChanged:(NSEvent *)e {
	if (e.keyCode == 57) { goCaps(); return; }
	NSUInteger f = e.modifierFlags; // the low bits tell left from right
	static const NSUInteger side[] = {0x10, 0x08, 0x02, 0x20, 0x01, 0x04, 0x40, 0x2000};
	unsigned bits = 0;
	for (int i = 0; i < 8; i++) if (f & side[i]) bits |= 1u << i;
	// Some keyboards don't say which side: take the left one.
	if ((f & NSEventModifierFlagCommand) && !(bits & 3)) bits |= 2;
	if ((f & NSEventModifierFlagShift) && !(bits & 0x24)) bits |= 4;
	if ((f & NSEventModifierFlagOption) && !(bits & 0x48)) bits |= 8;
	if ((f & NSEventModifierFlagControl) && !(bits & 0x90)) bits |= 0x10;
	goModifiers(bits);
}
@end

@interface NRButton : NSButton
@property NSDictionary *el;
@end
@implementation NRButton
- (BOOL)isFlipped { return YES; }
- (void)drawRect:(NSRect)r {
	NSRect b = self.bounds;
	NSInteger back = num(self.el, @"Back");
	[colour(0x14161A) setFill];
	NSRectFill(b);
	[colour(self.isHighlighted ? (back == 0xFFFFFF ? 0xDDDDDD : 0x3A3E46) : back) setFill];
	NSRectFill(NSInsetRect(b, 2, 2));
	NSDictionary *a = look(num(self.el, @"Size"), num(self.el, @"Bold"), colour(num(self.el, @"Ink")), YES, YES);
	NSString *t = str(self.el, @"T");
	CGFloat h = [t sizeWithAttributes:a].height;
	[t drawInRect:NSMakeRect(2, floor((b.size.height - h) / 2), b.size.width - 4, h) withAttributes:a];
}
- (NSRect)focusRingMaskBounds { return self.bounds; }
- (void)drawFocusRingMask { NSRectFill(self.bounds); }
@end

@interface NRHit : NSButton
@end
@implementation NRHit
- (void)drawRect:(NSRect)r {
	if (self.isHighlighted) { [[NSColor colorWithWhite:0 alpha:0.15] setFill]; NSRectFillUsingOperation(self.bounds, NSCompositingOperationSourceOver); }
}
- (NSRect)focusRingMaskBounds { return self.bounds; }
- (void)drawFocusRingMask { NSRectFill(self.bounds); }
@end

@interface NRArrow : NSImageView
@end
@implementation NRArrow
- (NSView *)hitTest:(NSPoint)p { return nil; }
@end

@interface NRBack : NSView <NSTextFieldDelegate>
@property NSArray *els;
@property NSInteger back;
@property NSString *page;
@property NSMutableDictionary<NSString *, NSView *> *kids;
@property NSMutableDictionary<NSString *, NSString *> *given; // what each box started with
@end

static NSWindow *window;
static NRBack *back;
static NSStatusItem *item;

static NSInteger rank(NSView *v) {
	if ([v isKindOfClass:NRPicture.class]) return 0;
	if ([v isKindOfClass:NRHit.class]) return 1;
	if ([v isKindOfClass:NRArrow.class]) return 3;
	return 2;
}
static NSComparisonResult byRank(__kindof NSView *a, __kindof NSView *b, void *x) {
	NSInteger i = rank(a), j = rank(b);
	return i < j ? NSOrderedAscending : i > j ? NSOrderedDescending : NSOrderedSame;
}

@implementation NRBack
- (BOOL)isFlipped { return YES; }
- (BOOL)isOpaque { return YES; }
- (void)setFrameSize:(NSSize)s {
	[super setFrameSize:s];
	goResize((int)s.width, (int)s.height);
}
- (void)drawRect:(NSRect)r {
	[colour(self.back) setFill];
	NSRectFill(r);
	for (NSDictionary *e in self.els) {
		NSRect p = place(e);
		if (!NSIntersectsRect(p, r)) continue;
		NSString *k = e[@"K"];
		if ([k isEqual:@"fill"]) {
			[colour(num(e, @"Back")) setFill];
			NSRectFill(NSIntersectionRect(p, r));
		} else if ([k isEqual:@"text"]) {
			[str(e, @"T") drawInRect:p withAttributes:look(num(e, @"Size"), num(e, @"Bold"), colour(num(e, @"Ink")), [e[@"Mid"] boolValue], [e[@"One"] boolValue])];
		}
	}
}
- (void)pressed:(NSControl *)s { goPress((int)s.tag); }
- (BOOL)control:(NSControl *)c textView:(NSTextView *)v doCommandBySelector:(SEL)s {
	if (s == @selector(insertNewline:)) { goEnter(); return YES; }
	if (s == @selector(cancelOperation:)) { goEscape(); return YES; }
	return NO;
}

- (NSView *)make:(NSDictionary *)e {
	NSString *k = e[@"K"];
	NSRect p = place(e);
	if ([k isEqual:@"pic"]) return [[NRPicture alloc] initWithFrame:p];
	if ([k isEqual:@"arrow"]) {
		NRArrow *a = [[NRArrow alloc] initWithFrame:p];
		a.image = NSCursor.arrowCursor.image;
		a.imageAlignment = NSImageAlignTopLeft;
		a.imageScaling = NSImageScaleNone;
		return a;
	}
	if ([k isEqual:@"field"]) {
		NSTextField *f = [e[@"On"] boolValue] ? [[NSSecureTextField alloc] initWithFrame:p] : [[NSTextField alloc] initWithFrame:p];
		f.font = font(num(e, @"Size"), 600);
		f.appearance = [NSAppearance appearanceNamed:NSAppearanceNameAqua];
		f.delegate = self;
		f.usesSingleLineMode = YES;
		f.contentType = nil;
		return f;
	}
	NSButton *b;
	if ([k isEqual:@"check"]) {
		b = [NSButton checkboxWithTitle:@"" target:self action:@selector(pressed:)];
		b.appearance = [NSAppearance appearanceNamed:NSAppearanceNameAqua];
	} else {
		b = [k isEqual:@"hit"] ? [[NRHit alloc] initWithFrame:p] : [[NRButton alloc] initWithFrame:p];
		b.bordered = NO;
		b.title = @"";
		b.target = self;
		b.action = @selector(pressed:);
		b.refusesFirstResponder = [k isEqual:@"button"] && [self.page isEqual:@"big"]; // the keys belong to the other PC
	}
	return b;
}

- (void)show:(NSDictionary *)s {
	NSString *page = s[@"Page"];
	BOOL fresh = ![page isEqual:self.page];
	self.page = page;
	self.back = num(s, @"Back");
	self.els = s[@"Els"];
	if (!self.kids) { self.kids = [NSMutableDictionary new]; self.given = [NSMutableDictionary new]; }
	NSMutableSet *seen = [NSMutableSet new];
	BOOL added = NO;
	NSTextField *first = nil;
	NRPicture *big = nil;
	for (NSDictionary *e in self.els) {
		NSString *k = e[@"K"];
		if ([k isEqual:@"fill"] || [k isEqual:@"text"]) continue;
		NSInteger n = num(e, @"ID");
		NSString *key = [NSString stringWithFormat:@"%@%@%ld", page, k, (long)n];
		NSView *v = self.kids[key];
		[seen addObject:key];
		if (!v) {
			v = [self make:e];
			self.kids[key] = v;
			[self addSubview:v];
			added = YES;
		}
		NSRect p = place(e);
		if (!NSEqualRects(v.frame, p)) v.frame = p;
		NSString *t = str(e, @"T");
		if ([v isKindOfClass:NSControl.class]) ((NSControl *)v).tag = n;
		if ([v isKindOfClass:NRPicture.class]) {
			NRPicture *q = (NRPicture *)v;
			if (q.slot != num(e, @"Slot") || q.number != n) {
				q.slot = num(e, @"Slot");
				q.number = n;
				[q updateTrackingAreas];
				[q soon];
			}
			if (n == idBig) {
				big = q;
				if (q.shape != num(s, @"Shape")) { q.shape = num(s, @"Shape"); [self.window invalidateCursorRectsForView:q]; }
			}
		} else if ([v isKindOfClass:NSTextField.class]) {
			NSTextField *f = (NSTextField *)v;
			if (![self.given[key] isEqual:t]) { f.stringValue = t; self.given[key] = t; }
			if (!first || first.stringValue.length) first = f; // the first empty one, or the last
		} else if ([k isEqual:@"check"]) {
			NSButton *b = (NSButton *)v;
			b.attributedTitle = [[NSAttributedString alloc] initWithString:t attributes:look(num(e, @"Size"), num(e, @"Bold"), colour(num(e, @"Ink")), NO, YES)];
			b.state = [e[@"On"] boolValue] ? NSControlStateValueOn : NSControlStateValueOff;
		} else if ([k isEqual:@"button"]) {
			NRButton *b = (NRButton *)v;
			if (![b.el isEqual:e]) { b.el = e; b.accessibilityLabel = t; b.needsDisplay = YES; }
		} else if ([k isEqual:@"hit"]) {
			((NSButton *)v).accessibilityLabel = t;
		}
	}
	for (NSString *key in self.kids.allKeys) {
		if ([seen containsObject:key]) continue;
		[self.kids[key] removeFromSuperview];
		[self.kids removeObjectForKey:key];
		[self.given removeObjectForKey:key];
	}
	if (added) [self sortSubviewsUsingFunction:byRank context:NULL];
	self.needsDisplay = YES;
	if (big && self.window.firstResponder != big) [self.window makeFirstResponder:big];
	if (fresh && first) { [self.window makeFirstResponder:first]; [first selectText:nil]; }
	else if (fresh && !big) [self.window makeFirstResponder:nil];
}

- (NSDragOperation)draggingEntered:(id<NSDraggingInfo>)s { return NSDragOperationCopy; }
- (NSDragOperation)draggingUpdated:(id<NSDraggingInfo>)s { return NSDragOperationCopy; }
- (BOOL)performDragOperation:(id<NSDraggingInfo>)s {
	NSArray<NSURL *> *l = [s.draggingPasteboard readObjectsForClasses:@[NSURL.class] options:@{NSPasteboardURLReadingFileURLsOnlyKey: @YES}];
	NSMutableArray *p = [NSMutableArray new];
	for (NSURL *u in l) if (u.path) [p addObject:u.path];
	NSData *j = [NSJSONSerialization dataWithJSONObject:p options:0 error:nil];
	NSPoint at = [self convertPoint:s.draggingLocation fromView:nil];
	goDrop((int)at.x, (int)at.y, (char *)[[NSString alloc] initWithData:j encoding:NSUTF8StringEncoding].UTF8String);
	return p.count > 0;
}
@end

// ---- The app around it.

@interface NRWindow : NSWindow
@end
@implementation NRWindow
// Without edges, macOS wouldn't let it have the keyboard or the place under the menu bar.
- (BOOL)canBecomeKeyWindow { return YES; }
- (BOOL)canBecomeMainWindow { return YES; }
- (NSRect)constrainFrameRect:(NSRect)r toScreen:(NSScreen *)s { return self.styleMask & NSWindowStyleMaskTitled ? [super constrainFrameRect:r toScreen:s] : r; }
// While a PC is open big, shortcuts like Command+C and Command+Q are for it, not for this app.
- (BOOL)performKeyEquivalent:(NSEvent *)e {
	if ([self.firstResponder isKindOfClass:NRPicture.class] && e.type == NSEventTypeKeyDown) {
		goKey(e.keyCode, 1);
		return YES;
	}
	return [super performKeyEquivalent:e];
}
@end

@interface NRApp : NSApplication
@end
@implementation NRApp
- (void)sendEvent:(NSEvent *)e { // macOS doesn't say when a key is let go while Command is down
	if (e.type == NSEventTypeKeyUp && (e.modifierFlags & NSEventModifierFlagCommand)) [self.keyWindow sendEvent:e];
	else [super sendEvent:e];
}
@end

@interface NRBoss : NSObject <NSApplicationDelegate, NSWindowDelegate, NSMenuDelegate>
@end
static NRBoss *boss;

static NSMenuItem *entry(NSMenu *m, NSString *t, SEL s, NSString *key, id to) {
	NSMenuItem *i = [m addItemWithTitle:t action:s keyEquivalent:key];
	if (to) i.target = to;
	return i;
}

static NSImage *mark(void) {
	NSImage *i = [NSImage imageWithSize:NSMakeSize(18, 18) flipped:YES drawingHandler:^BOOL(NSRect r) {
		NSBezierPath *p = [NSBezierPath bezierPathWithRoundedRect:NSMakeRect(1.5, 2.5, 15, 11) xRadius:1.5 yRadius:1.5];
		p.lineWidth = 1.5;
		[NSColor.blackColor set];
		[p stroke];
		NSBezierPath *a = [NSBezierPath bezierPath];
		[a moveToPoint:NSMakePoint(7, 5)];
		[a lineToPoint:NSMakePoint(7, 15.5)];
		[a lineToPoint:NSMakePoint(9.6, 13)];
		[a lineToPoint:NSMakePoint(13.6, 12.6)];
		[a closePath];
		[a fill];
		return YES;
	}];
	i.template = YES;
	return i;
}

@implementation NRBoss
- (void)applicationDidFinishLaunching:(NSNotification *)n {
	NSMenu *bar = [NSMenu new], *app = [NSMenu new], *edit = [[NSMenu alloc] initWithTitle:@"Edit"], *win = [[NSMenu alloc] initWithTitle:@"Window"];
	entry(app, @"Hide Next Room", @selector(hide:), @"h", nil);
	[app addItem:NSMenuItem.separatorItem];
	entry(app, @"Quit Next Room", @selector(quit:), @"q", self);
	entry(edit, @"Undo", @selector(undo:), @"z", nil);
	entry(edit, @"Cut", @selector(cut:), @"x", nil);
	entry(edit, @"Copy", @selector(copy:), @"c", nil);
	entry(edit, @"Paste", @selector(paste:), @"v", nil);
	entry(edit, @"Select All", @selector(selectAll:), @"a", nil);
	entry(win, @"Close", @selector(performClose:), @"w", nil);
	entry(win, @"Minimize", @selector(performMiniaturize:), @"m", nil);
	entry(win, @"Full Screen", @selector(full:), @"f", self).keyEquivalentModifierMask = NSEventModifierFlagCommand | NSEventModifierFlagControl;
	for (NSMenu *m in @[app, edit, win]) [bar addItemWithTitle:m.title action:nil keyEquivalent:@""].submenu = m;
	NSApp.mainMenu = bar;
	NSApp.windowsMenu = win;

	startGPU();
	window = [[NRWindow alloc] initWithContentRect:NSMakeRect(0, 0, 1180, 750) styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable backing:NSBackingStoreBuffered defer:NO];
	NSSize room = window.screen ? window.screen.visibleFrame.size : NSScreen.mainScreen.visibleFrame.size;
	if (room.width > 0 && (room.width < 1180 || room.height < 800)) [window setContentSize:NSMakeSize(MAX(1000, MIN(1180, room.width)), MAX(560, MIN(750, room.height - 40)))];
	window.title = @"Next Room";
	window.releasedWhenClosed = NO;
	window.contentMinSize = NSMakeSize(1000, 560);
	window.collectionBehavior = NSWindowCollectionBehaviorFullScreenNone;
	window.tabbingMode = NSWindowTabbingModeDisallowed;
	window.delegate = self;
	back = [[NRBack alloc] initWithFrame:NSMakeRect(0, 0, 1180, 750)];
	back.back = 0x8DB8FF;
	[back registerForDraggedTypes:@[NSPasteboardTypeFileURL]];
	window.contentView = back;
	[window center];
	if ([window setFrameUsingName:@"main"]) {}
	[window setFrameAutosaveName:@"main"];

	item = [NSStatusBar.systemStatusBar statusItemWithLength:NSSquareStatusItemLength];
	item.button.image = mark();
	item.button.toolTip = @"Next Room";
	NSMenu *m = [NSMenu new];
	m.delegate = self;
	item.menu = m;
	goReady();
}
- (void)menuNeedsUpdate:(NSMenu *)m {
	[m removeAllItems];
	entry(m, @"Open Next Room", @selector(open:), @"", self);
	entry(m, @"Start when I sign in", @selector(login:), @"", self).state = goAtLogin() ? NSControlStateValueOn : NSControlStateValueOff;
	[m addItem:NSMenuItem.separatorItem];
	entry(m, @"Quit", @selector(quit:), @"", self);
}
- (void)open:(id)s { goReopen(); }
- (void)login:(id)s { goPress(127); }
- (void)full:(id)s { goPress(138); }
- (void)quit:(id)s { goPress(131); }
- (BOOL)applicationShouldHandleReopen:(NSApplication *)a hasVisibleWindows:(BOOL)v { if (!v || window.isMiniaturized) goReopen(); return NO; }
- (BOOL)applicationSupportsSecureRestorableState:(NSApplication *)a { return YES; }
- (BOOL)windowShouldClose:(NSWindow *)w { goClose(); return NO; }
- (void)windowDidBecomeKey:(NSNotification *)n { goFocus(1); }
- (void)windowDidResignKey:(NSNotification *)n { goFocus(0); }
- (void)windowDidMiniaturize:(NSNotification *)n { goMinimized(1); }
- (void)windowDidDeminiaturize:(NSNotification *)n { goMinimized(0); }
@end

void nrRun(void) {
	@autoreleasepool {
		[NRApp sharedApplication];
		boss = [NRBoss new];
		NSApp.delegate = boss;
		[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
		[NSApp run];
	}
}

void nrLater(int n) { dispatch_async(dispatch_get_main_queue(), ^{ goDo(n); }); }

void nrSize(int *w, int *h) {
	*w = (int)back.bounds.size.width;
	*h = (int)back.bounds.size.height;
}

void nrScene(const void *json, int n) {
	NSDictionary *s = [NSJSONSerialization JSONObjectWithData:[NSData dataWithBytes:json length:n] options:0 error:nil];
	if (s) [back show:s];
}

void nrPicture(int slot, int w, int h, const void *px, int x, int y, int rw, int rh) {
	if (!gpu) return;
	id<MTLTexture> t = pictures[@(slot)];
	if (!t || t.width != w || t.height != h) {
		t = [gpu newTextureWithDescriptor:[MTLTextureDescriptor texture2DDescriptorWithPixelFormat:MTLPixelFormatBGRA8Unorm width:w height:h mipmapped:NO]];
		pictures[@(slot)] = t;
		x = y = 0;
		rw = w;
		rh = h;
	}
	[t replaceRegion:MTLRegionMake2D(x, y, rw, rh) mipmapLevel:0 withBytes:(const char *)px + (y * w + x) * 4 bytesPerRow:w * 4];
	for (NSView *v in back.subviews)
		if ([v isKindOfClass:NRPicture.class] && ((NRPicture *)v).slot == slot) [(NRPicture *)v soon];
}

char *nrValue(int n) {
	for (NSView *v in back.subviews)
		if ([v isKindOfClass:NSTextField.class] && ((NSTextField *)v).tag == n) return strdup(((NSTextField *)v).stringValue.UTF8String);
	return NULL;
}

void nrAsk(const char *text, const char *yes, const char *no, int n) {
	NSString *all = @(text);
	NSRange cut = [all rangeOfString:@"\n\n"];
	NSAlert *a = [NSAlert new];
	a.messageText = cut.location == NSNotFound ? all : [all substringToIndex:cut.location];
	a.informativeText = cut.location == NSNotFound ? @"" : [all substringFromIndex:NSMaxRange(cut)];
	[a addButtonWithTitle:@(yes)];
	if (*no) [a addButtonWithTitle:@(no)].keyEquivalent = @"\033";
	if (window.isVisible) {
		[a beginSheetModalForWindow:window completionHandler:^(NSModalResponse r) { goAnswer(n, r == NSAlertFirstButtonReturn); }];
		return;
	}
	dispatch_async(dispatch_get_main_queue(), ^{
		[NSApp activateIgnoringOtherApps:YES];
		a.window.level = NSFloatingWindowLevel;
		goAnswer(n, [a runModal] == NSAlertFirstButtonReturn);
	});
}

uint32_t nrSeq(void) { return (uint32_t)NSPasteboard.generalPasteboard.changeCount; }
int nrClipSecret(void) {
	NSArray *t = NSPasteboard.generalPasteboard.types;
	return [t containsObject:@"org.nspasteboard.ConcealedType"] || [t containsObject:@"org.nspasteboard.TransientType"];
}
char *nrClipFiles(void) {
	NSArray<NSURL *> *l = [NSPasteboard.generalPasteboard readObjectsForClasses:@[NSURL.class] options:@{NSPasteboardURLReadingFileURLsOnlyKey: @YES}];
	NSMutableArray *p = [NSMutableArray new];
	for (NSURL *u in l) if (u.path) [p addObject:u.path];
	if (!p.count) return NULL;
	NSData *j = [NSJSONSerialization dataWithJSONObject:p options:0 error:nil];
	return strdup([[NSString alloc] initWithData:j encoding:NSUTF8StringEncoding].UTF8String);
}
char *nrClipString(int html) {
	NSString *s = [NSPasteboard.generalPasteboard stringForType:html ? NSPasteboardTypeHTML : NSPasteboardTypeString];
	return s.UTF8String ? strdup(s.UTF8String) : NULL;
}
void *nrClipPNG(int *n) {
	NSPasteboard *b = NSPasteboard.generalPasteboard;
	NSData *d = [b dataForType:NSPasteboardTypePNG];
	if (!d) {
		NSData *t = [b dataForType:NSPasteboardTypeTIFF];
		if (t) d = [[NSBitmapImageRep imageRepWithData:t] representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
	}
	if (!d.length || d.length > 200 << 20) return NULL;
	void *p = malloc(d.length);
	memcpy(p, d.bytes, d.length);
	*n = (int)d.length;
	return p;
}
int nrClipWrite(const char *text, const char *html, const void *png, int n) {
	NSPasteboard *b = NSPasteboard.generalPasteboard;
	[b clearContents];
	BOOL ok = YES;
	if (*text) ok = [b setString:@(text) forType:NSPasteboardTypeString] && ok;
	if (*html) ok = [b setString:@(html) forType:NSPasteboardTypeHTML] && ok;
	if (n > 0) ok = [b setData:[NSData dataWithBytes:png length:n] forType:NSPasteboardTypePNG] && ok;
	return ok;
}
int nrClipWriteFiles(const char *json) {
	NSArray *l = [NSJSONSerialization JSONObjectWithData:[NSData dataWithBytes:json length:strlen(json)] options:0 error:nil];
	NSMutableArray *u = [NSMutableArray new];
	for (NSString *p in l) [u addObject:[NSURL fileURLWithPath:p]];
	[NSPasteboard.generalPasteboard clearContents];
	return u.count && [NSPasteboard.generalPasteboard writeObjects:u];
}

void nrPick(const char *title, int n) {
	NSOpenPanel *p = [NSOpenPanel openPanel];
	p.message = @(title);
	p.prompt = @"Send";
	p.allowsMultipleSelection = YES;
	p.canChooseDirectories = YES;
	p.canChooseFiles = YES;
	[p beginSheetModalForWindow:window completionHandler:^(NSModalResponse r) {
		NSMutableArray *l = [NSMutableArray new];
		if (r == NSModalResponseOK) for (NSURL *u in p.URLs) if (u.path) [l addObject:u.path];
		NSData *j = [NSJSONSerialization dataWithJSONObject:l options:0 error:nil];
		goPicked(n, (char *)[[NSString alloc] initWithData:j encoding:NSUTF8StringEncoding].UTF8String);
	}];
}
void nrReveal(const char *dir) { [NSWorkspace.sharedWorkspace openURL:[NSURL fileURLWithPath:@(dir)]]; }

void nrAppear(int on) {
	if (on) {
		[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
		if (window.isMiniaturized) [window deminiaturize:nil];
		[window makeKeyAndOrderFront:nil];
		[NSApp activateIgnoringOtherApps:YES];
	} else {
		[window orderOut:nil];
		[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory]; // out of the Dock, still in the menu bar
	}
}

// ---- Full screen: one window over the menu bar, the Dock and every desktop.

static NSRect wasAt;
static NSWindowStyleMask wasStyle;
static NSTimer *watching;
static id outside;
static BOOL held;
static void *shortcuts; // macOS's own, while they're off

static void rules(void) {
	NSApplicationPresentationOptions o = NSApplicationPresentationDefault;
	if (watching) o |= NSApplicationPresentationHideDock | NSApplicationPresentationHideMenuBar;
	if (held) o |= NSApplicationPresentationDisableProcessSwitching | NSApplicationPresentationDisableHideApplication | NSApplicationPresentationDisableAppleMenu;
	if (NSApp.presentationOptions != o) NSApp.presentationOptions = o;
	if (held && !shortcuts) shortcuts = PushSymbolicHotKeyMode(kHIHotKeyModeAllDisabled); // works once this app may use the keyboard
	else if (!held && shortcuts) { PopSymbolicHotKeyMode(shortcuts); shortcuts = NULL; }
}

static void keepIn(void) { // a click on another screen would take the keyboard away
	if (!held || !NSApp.isActive) return;
	NSPoint p = NSEvent.mouseLocation;
	NSRect f = window.frame;
	if (p.x >= NSMinX(f) && p.x <= NSMaxX(f) && p.y >= NSMinY(f) && p.y <= NSMaxY(f)) return;
	CGFloat x = MIN(MAX(p.x, NSMinX(f) + 1), NSMaxX(f) - 2), y = MIN(MAX(p.y, NSMinY(f) + 1), NSMaxY(f) - 1);
	CGWarpMouseCursorPosition(CGPointMake(x, NSMaxY(NSScreen.screens[0].frame) - y));
	CGAssociateMouseAndMouseCursorPosition(true);
}

void nrHold(int on) {
	if (held == !!on) return;
	held = !!on;
	rules();
}

int nrFull(int on) {
	if (!on == !watching) return 0;
	if (!on) {
		[watching invalidate];
		watching = nil;
		if (outside) [NSEvent removeMonitor:outside];
		outside = nil;
		held = NO;
		rules();
		window.styleMask = wasStyle;
		window.title = @"Next Room";
		window.collectionBehavior = NSWindowCollectionBehaviorFullScreenNone;
		[window setFrame:wasAt display:YES];
		[window setFrameAutosaveName:@"main"];
		[window makeKeyAndOrderFront:nil];
		return 0;
	}
	NSScreen *s = window.screen ?: NSScreen.mainScreen;
	wasAt = window.frame;
	wasStyle = window.styleMask;
	[window setFrameAutosaveName:@""]; // it should open the way it was, not like this
	watching = [NSTimer timerWithTimeInterval:0.1 repeats:YES block:^(NSTimer *t) {
		NSRect f = window.screen.frame;
		if (!NSIsEmptyRect(f) && !NSEqualRects(f, window.frame)) [window setFrame:f display:YES];
		keepIn();
		NSPoint p = NSEvent.mouseLocation;
		f = window.frame;
		goFull((int)(p.x - f.origin.x), (int)(NSMaxY(f) - p.y), NSApp.isActive && window.isKeyWindow, NSEvent.pressedMouseButtons != 0);
	}];
	[NSRunLoop.mainRunLoop addTimer:watching forMode:NSRunLoopCommonModes];
	outside = [NSEvent addGlobalMonitorForEventsMatchingMask:NSEventMaskMouseMoved handler:^(NSEvent *e) { keepIn(); }];
	rules();
	window.styleMask = NSWindowStyleMaskBorderless;
	window.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces | NSWindowCollectionBehaviorFullScreenNone;
	[window setFrame:s.frame display:YES];
	[window makeKeyAndOrderFront:nil];
	if (@available(macOS 12.0, *)) return (int)ceil(s.safeAreaInsets.top);
	return 0;
}

int nrFront(void) {
	__block BOOL f = NO;
	if (NSThread.isMainThread) return NSApp.isActive && window.isKeyWindow;
	static _Atomic int known;
	dispatch_async(dispatch_get_main_queue(), ^{ known = NSApp.isActive && window.isKeyWindow; });
	f = known;
	return f;
}

void nrNotify(const char *title, const char *text) { // a bubble under the icon, so there's nothing to allow
	NSPopover *p = [NSPopover new];
	NSViewController *c = [NSViewController new];
	NSString *s = [NSString stringWithFormat:@"%s\n%s", title, text];
	NSMutableAttributedString *t = [[NSMutableAttributedString alloc] initWithString:@(title) attributes:@{NSFontAttributeName: font(14, 700)}];
	[t appendAttributedString:[[NSAttributedString alloc] initWithString:[@"\n" stringByAppendingString:@(text)] attributes:@{NSFontAttributeName: font(13, 400)}]];
	(void)s;
	NSTextField *f = [NSTextField wrappingLabelWithString:@""];
	f.attributedStringValue = t;
	f.preferredMaxLayoutWidth = 260;
	NSSize z = [f sizeThatFits:NSMakeSize(260, 1000)];
	f.frame = NSMakeRect(16, 14, 260, z.height);
	c.view = [[NSView alloc] initWithFrame:NSMakeRect(0, 0, 292, z.height + 28)];
	[c.view addSubview:f];
	p.contentViewController = c;
	p.behavior = NSPopoverBehaviorTransient;
	dispatch_after(dispatch_time(DISPATCH_TIME_NOW, NSEC_PER_SEC / 2), dispatch_get_main_queue(), ^{
		if (item.button.window) [p showRelativeToRect:item.button.bounds ofView:item.button preferredEdge:NSRectEdgeMinY];
	});
	dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 8 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{ [p close]; });
}
void nrQuit(void) { exit(0); }

// ---- Controllers.

static GCExtendedGamepad *pad(int slot, GCController **c) {
	int n = 0;
	for (GCController *g in GCController.controllers) {
		if (!g.extendedGamepad) continue;
		if (n++ == slot) { if (c) *c = g; return g.extendedGamepad; }
	}
	return nil;
}
int nrPad(int slot, uint8_t *out) {
	@autoreleasepool {
		GCExtendedGamepad *g = pad(slot, NULL);
		if (!g) return 0;
		uint16_t b = 0;
		struct { GCControllerButtonInput *in; int bit; } l[] = {
			{g.dpad.up, 1}, {g.dpad.down, 2}, {g.dpad.left, 4}, {g.dpad.right, 8}, {g.buttonMenu, 0x10}, {g.buttonOptions, 0x20},
			{g.leftThumbstickButton, 0x40}, {g.rightThumbstickButton, 0x80}, {g.leftShoulder, 0x100}, {g.rightShoulder, 0x200}, {g.buttonHome, 0x400},
			{g.buttonA, 0x1000}, {g.buttonB, 0x2000}, {g.buttonX, 0x4000}, {g.buttonY, 0x8000},
		};
		for (size_t i = 0; i < sizeof l / sizeof *l; i++) if (l[i].in.isPressed) b |= l[i].bit;
		int16_t a[4] = {
			(int16_t)(g.leftThumbstick.xAxis.value * 32767), (int16_t)(g.leftThumbstick.yAxis.value * 32767),
			(int16_t)(g.rightThumbstick.xAxis.value * 32767), (int16_t)(g.rightThumbstick.yAxis.value * 32767),
		};
		memcpy(out, &b, 2);
		out[2] = (uint8_t)(g.leftTrigger.value * 255);
		out[3] = (uint8_t)(g.rightTrigger.value * 255);
		memcpy(out + 4, a, 8);
		return 1;
	}
}
static CHHapticEngine *engines[4];
static id<CHHapticPatternPlayer> motors[4];
void nrPadRumble(int slot, int large, int small) {
	@autoreleasepool {
		if (slot < 0 || slot > 3) return;
		[motors[slot] stopAtTime:0 error:nil];
		motors[slot] = nil;
		GCController *c = nil;
		pad(slot, &c);
		if (!c.haptics || !(large || small)) return;
		if (!engines[slot]) {
			engines[slot] = [c.haptics createEngineWithLocality:GCHapticsLocalityDefault];
			engines[slot].resetHandler = ^{ engines[slot] = nil; };
			engines[slot].stoppedHandler = ^(CHHapticEngineStoppedReason r) { engines[slot] = nil; };
		}
		if (![engines[slot] startAndReturnError:nil]) return;
		float power = fmaxf(large, small * 0.6f) / 255, sharp = small > large ? 0.8f : 0.2f;
		CHHapticEvent *e = [[CHHapticEvent alloc] initWithEventType:CHHapticEventTypeHapticContinuous parameters:@[
			[[CHHapticEventParameter alloc] initWithParameterID:CHHapticEventParameterIDHapticIntensity value:power],
			[[CHHapticEventParameter alloc] initWithParameterID:CHHapticEventParameterIDHapticSharpness value:sharp]] relativeTime:0 duration:30];
		CHHapticPattern *p = [[CHHapticPattern alloc] initWithEvents:@[e] parameters:@[] error:nil];
		motors[slot] = [engines[slot] createPlayerWithPattern:p error:nil];
		[motors[slot] startAtTime:0 error:nil];
	}
}

// ---- Sound.

static AudioQueueRef sound;
static void more(void *x, AudioQueueRef q, AudioQueueBufferRef b) {
	goFill(b->mAudioData, (int)(b->mAudioDataBytesCapacity / 4));
	b->mAudioDataByteSize = b->mAudioDataBytesCapacity;
	AudioQueueEnqueueBuffer(q, b, 0, NULL);
}
int nrSoundStart(void) {
	AudioStreamBasicDescription f = {48000, kAudioFormatLinearPCM, kAudioFormatFlagIsSignedInteger | kAudioFormatFlagIsPacked, 4, 1, 4, 2, 16, 0};
	OSStatus e = AudioQueueNewOutput(&f, more, NULL, NULL, NULL, 0, &sound);
	if (e) return (int)e;
	for (int i = 0; i < 4; i++) {
		AudioQueueBufferRef b;
		if ((e = AudioQueueAllocateBuffer(sound, 480 * 4, &b))) break;
		more(NULL, sound, b);
	}
	if (!e) e = AudioQueueStart(sound, NULL);
	if (e) { AudioQueueDispose(sound, true); sound = NULL; }
	return (int)e;
}
void nrSoundStop(void) {
	if (!sound) return;
	AudioQueueStop(sound, true);
	AudioQueueDispose(sound, true);
	sound = NULL;
}
