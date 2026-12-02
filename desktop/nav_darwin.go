//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#import <dispatch/dispatch.h>

extern void traceHandleMouseNav(int dir);

static id traceMouseNavMonitor = nil;

static void traceInstallMouseNavMonitor(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (traceMouseNavMonitor != nil) {
			return;
		}
		id monitor = [NSEvent addLocalMonitorForEventsMatchingMask:NSEventMaskOtherMouseUp handler:^NSEvent *(NSEvent *event) {
			NSWindow *eventWindow = [event window];
			NSWindow *keyWindow = [NSApp keyWindow];
			if (eventWindow != nil && keyWindow != nil && eventWindow != keyWindow) {
				return event;
			}
			NSInteger btn = [event buttonNumber];
			if (btn == 3) {
				traceHandleMouseNav(-1);
			} else if (btn == 4) {
				traceHandleMouseNav(1);
			}
			return event;
		}];
		if (monitor != nil) {
			traceMouseNavMonitor = [monitor retain];
		}
	});
}

static void traceRemoveMouseNavMonitor(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (traceMouseNavMonitor != nil) {
			[NSEvent removeMonitor:traceMouseNavMonitor];
			[traceMouseNavMonitor release];
			traceMouseNavMonitor = nil;
		}
	});
}
*/
import "C"

import (
	"context"
	"sync"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

var (
	mouseNavMu  sync.Mutex
	mouseNavCtx context.Context
)

//export traceHandleMouseNav
func traceHandleMouseNav(dir C.int) {
	mouseNavMu.Lock()
	ctx := mouseNavCtx
	mouseNavMu.Unlock()
	if ctx == nil {
		return
	}
	direction := "forward"
	if dir < 0 {
		direction = "back"
	}
	// Dispatch off the AppKit event thread so WindowExecJS cannot deadlock.
	go wruntime.WindowExecJS(ctx, "window.dispatchEvent(new CustomEvent('trace-agent:nav',{detail:'"+direction+"'}))")
}

func installMouseNavMonitor(ctx context.Context) {
	mouseNavMu.Lock()
	mouseNavCtx = ctx
	mouseNavMu.Unlock()
	C.traceInstallMouseNavMonitor()
}

func removeMouseNavMonitor() {
	mouseNavMu.Lock()
	mouseNavCtx = nil
	mouseNavMu.Unlock()
	C.traceRemoveMouseNavMonitor()
}
