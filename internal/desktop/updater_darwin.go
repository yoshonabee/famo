//go:build darwin && !ios

package desktop

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>
#include <stdlib.h>

// Sparkle is loaded at run time from Contents/Frameworks so builds without the
// framework (development builds, go test) still compile and link. These
// protocols declare only the Sparkle 2 API Famo uses.
@protocol FamoSparkleUpdater <NSObject>
@property (nonatomic, readonly) BOOL canCheckForUpdates;
@property (nonatomic) BOOL automaticallyChecksForUpdates;
@end

@protocol FamoSparkleController <NSObject>
- (instancetype)initWithStartingUpdater:(BOOL)startUpdater updaterDelegate:(id)updaterDelegate userDriverDelegate:(id)userDriverDelegate;
@property (nonatomic, readonly) id<FamoSparkleUpdater> updater;
- (void)checkForUpdates:(id)sender;
@end

static id<FamoSparkleController> famoUpdaterController = nil;

static NSString *famoInfoString(NSString *key) {
	id value = [NSBundle.mainBundle objectForInfoDictionaryKey:key];
	if ([value isKindOfClass:NSString.class] && [(NSString *)value length] > 0) {
		return value;
	}
	return nil;
}

static char *famoBundleString(const char *key) {
	@autoreleasepool {
		NSString *value = famoInfoString([NSString stringWithUTF8String:key]);
		return value == nil ? NULL : strdup(value.UTF8String);
	}
}

static NSString *famoSparklePath(void) {
	NSString *frameworks = NSBundle.mainBundle.privateFrameworksPath;
	return frameworks == nil ? nil : [frameworks stringByAppendingPathComponent:@"Sparkle.framework"];
}

// Updates are enabled only when the build provides a feed URL, an EdDSA public
// key, and a bundled Sparkle framework.
static int famoUpdaterConfigured(void) {
	@autoreleasepool {
		NSBundle *bundle = NSBundle.mainBundle;
		if (bundle.bundleIdentifier == nil ||
		    [bundle.bundleURL.pathExtension caseInsensitiveCompare:@"app"] != NSOrderedSame ||
		    famoInfoString(@"SUFeedURL") == nil || famoInfoString(@"SUPublicEDKey") == nil) {
			return 0;
		}
		NSString *path = famoSparklePath();
		return path != nil && [NSFileManager.defaultManager fileExistsAtPath:path];
	}
}

static int famoUpdaterStart(void) {
	@autoreleasepool {
		if (famoUpdaterController != nil) {
			return 1;
		}
		if (!famoUpdaterConfigured()) {
			return 0;
		}
		NSBundle *framework = [NSBundle bundleWithPath:famoSparklePath()];
		NSError *error = nil;
		if (framework == nil || ![framework loadAndReturnError:&error]) {
			NSLog(@"Could not load Sparkle: %@", error);
			return 0;
		}
		Class controllerClass = NSClassFromString(@"SPUStandardUpdaterController");
		if (controllerClass == nil) {
			NSLog(@"Sparkle does not provide SPUStandardUpdaterController");
			return 0;
		}
		famoUpdaterController = [(id<FamoSparkleController>)[controllerClass alloc]
			initWithStartingUpdater:YES updaterDelegate:nil userDriverDelegate:nil];
		return famoUpdaterController != nil;
	}
}

static int famoUpdaterAutomaticChecks(void) {
	return famoUpdaterController != nil && famoUpdaterController.updater.automaticallyChecksForUpdates;
}

static void famoUpdaterSetAutomaticChecks(int enabled) {
	if (famoUpdaterController != nil) {
		famoUpdaterController.updater.automaticallyChecksForUpdates = enabled != 0;
	}
}

static int famoUpdaterCanCheck(void) {
	return famoUpdaterController != nil && famoUpdaterController.updater.canCheckForUpdates;
}

static void famoUpdaterCheck(void) {
	if (famoUpdaterController != nil) {
		[famoUpdaterController checkForUpdates:nil];
	}
}
*/
import "C"

import (
	"errors"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Updater exposes the optional Sparkle software updater. Distributors enable
// it by setting SUFeedURL and SUPublicEDKey in Info.plist and bundling
// Sparkle.framework; see scripts/build-macos.sh.
type Updater struct{}

type UpdaterStatus struct {
	Available       bool   `json:"available"`
	AutomaticChecks bool   `json:"automatic_checks"`
	CanCheck        bool   `json:"can_check"`
	Version         string `json:"version"`
}

var errUpdaterUnavailable = errors.New("software updates are not configured for this build")

// updaterConfigured reports whether this bundle is set up for updates without
// loading Sparkle.
func updaterConfigured() bool { return C.famoUpdaterConfigured() != 0 }

// start loads Sparkle and schedules automatic checks. It must run on the main
// thread after the application has finished launching.
func (*Updater) start() bool { return C.famoUpdaterStart() != 0 }

func (u *Updater) Status() UpdaterStatus {
	return application.InvokeSyncWithResult(func() UpdaterStatus {
		status := UpdaterStatus{Version: bundleString("CFBundleShortVersionString")}
		if !u.start() {
			return status
		}
		status.Available = true
		status.AutomaticChecks = C.famoUpdaterAutomaticChecks() != 0
		status.CanCheck = C.famoUpdaterCanCheck() != 0
		return status
	})
}

func (u *Updater) SetAutomaticChecks(enabled bool) error {
	return application.InvokeSyncWithError(func() error {
		if !u.start() {
			return errUpdaterUnavailable
		}
		value := C.int(0)
		if enabled {
			value = 1
		}
		C.famoUpdaterSetAutomaticChecks(value)
		return nil
	})
}

// CheckForUpdates starts a user-initiated check, which shows Sparkle's own
// progress and result windows.
func (u *Updater) CheckForUpdates() error {
	return application.InvokeSyncWithError(func() error {
		if !u.start() {
			return errUpdaterUnavailable
		}
		C.famoUpdaterCheck()
		return nil
	})
}

// bundleString reads a non-empty string from the main bundle's Info.plist.
func bundleString(key string) string {
	ckey := C.CString(key)
	defer C.free(unsafe.Pointer(ckey))
	value := C.famoBundleString(ckey)
	if value == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(value))
	return C.GoString(value)
}
