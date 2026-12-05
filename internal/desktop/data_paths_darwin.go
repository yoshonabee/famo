//go:build darwin && !ios

package desktop

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>
#include <stdlib.h>

static char *famoUserDefaultString(const char *key) {
	@autoreleasepool {
		NSString *value = [NSUserDefaults.standardUserDefaults stringForKey:[NSString stringWithUTF8String:key]];
		return value.length == 0 ? NULL : strdup(value.UTF8String);
	}
}
*/
import "C"

import (
	"path/filepath"
	"unsafe"
)

// User defaults keys that replace the default data paths. Unlike launch
// arguments they persist across relaunches, which keeps a separate test or
// secondary profile on its own data, for example after an in-app update:
//
//	defaults write <bundle-id> FamoDatabasePath /path/to/famo.db
const (
	DatabasePathDefaultsKey = "FamoDatabasePath"
	APIInfoPathDefaultsKey  = "FamoAPIInfoPath"
)

// DefaultsPath returns an absolute path stored under key in the app's user
// defaults, or fallback when it is unset or relative.
func DefaultsPath(key, fallback string) string {
	ckey := C.CString(key)
	defer C.free(unsafe.Pointer(ckey))
	value := C.famoUserDefaultString(ckey)
	if value == nil {
		return fallback
	}
	defer C.free(unsafe.Pointer(value))
	if path := C.GoString(value); filepath.IsAbs(path) {
		return path
	}
	return fallback
}
