//go:build darwin && cgo

package syncclient

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <stdlib.h>
#include <string.h>
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>

// Items written by Famo carry this comment. Items without it were created by
// other tools (for example the `security` command line tool) and are owned by
// that tool's code signature until Famo re-creates them.
#define FAMO_ITEM_MARKER "famo"

static CFMutableDictionaryRef famo_query(const char *service, const char *account) {
	CFMutableDictionaryRef q = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFStringRef s = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef a = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFDictionarySetValue(q, kSecClass, kSecClassGenericPassword);
	CFDictionarySetValue(q, kSecAttrService, s);
	CFDictionarySetValue(q, kSecAttrAccount, a);
	CFRelease(s);
	CFRelease(a);
	return q;
}

// famo_keychain_read returns the secret in *out (malloc'd, *outLen bytes).
// *owned is 1 when the item was created by Famo.
static OSStatus famo_keychain_read(const char *service, const char *account, void **out, size_t *outLen, int *owned) {
	CFMutableDictionaryRef q = famo_query(service, account);
	CFDictionarySetValue(q, kSecReturnData, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecReturnAttributes, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitOne);
	CFTypeRef result = NULL;
	OSStatus status = SecItemCopyMatching(q, &result);
	CFRelease(q);
	if (status != errSecSuccess) {
		return status;
	}
	CFDictionaryRef attrs = (CFDictionaryRef)result;
	CFDataRef data = CFDictionaryGetValue(attrs, kSecValueData);
	CFStringRef comment = CFDictionaryGetValue(attrs, kSecAttrComment);
	*owned = 0;
	if (comment != NULL && CFGetTypeID(comment) == CFStringGetTypeID()) {
		CFStringRef marker = CFSTR(FAMO_ITEM_MARKER);
		*owned = CFStringCompare(comment, marker, 0) == kCFCompareEqualTo;
	}
	if (data == NULL) {
		CFRelease(result);
		return errSecItemNotFound;
	}
	*outLen = (size_t)CFDataGetLength(data);
	*out = malloc(*outLen + 1);
	memcpy(*out, CFDataGetBytePtr(data), *outLen);
	CFRelease(result);
	return errSecSuccess;
}

static OSStatus famo_keychain_add(const char *service, const char *account, const void *secret, size_t secretLen) {
	CFMutableDictionaryRef q = famo_query(service, account);
	CFDataRef data = CFDataCreate(NULL, secret, (CFIndex)secretLen);
	CFStringRef marker = CFSTR(FAMO_ITEM_MARKER);
	CFDictionarySetValue(q, kSecValueData, data);
	CFDictionarySetValue(q, kSecAttrComment, marker);
	CFDictionarySetValue(q, kSecAttrAccessible, kSecAttrAccessibleWhenUnlocked);
	OSStatus status = SecItemAdd(q, NULL);
	CFRelease(data);
	CFRelease(q);
	return status;
}

static OSStatus famo_keychain_update(const char *service, const char *account, const void *secret, size_t secretLen) {
	CFMutableDictionaryRef q = famo_query(service, account);
	CFMutableDictionaryRef changes = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFDataRef data = CFDataCreate(NULL, secret, (CFIndex)secretLen);
	CFDictionarySetValue(changes, kSecValueData, data);
	CFDictionarySetValue(changes, kSecAttrComment, CFSTR(FAMO_ITEM_MARKER));
	OSStatus status = SecItemUpdate(q, changes);
	CFRelease(data);
	CFRelease(changes);
	CFRelease(q);
	return status;
}

static OSStatus famo_keychain_delete(const char *service, const char *account) {
	CFMutableDictionaryRef q = famo_query(service, account);
	OSStatus status = SecItemDelete(q);
	CFRelease(q);
	return status;
}
*/
import "C"

import (
	"context"
	"fmt"
	"log"
	"strings"
	"unsafe"
)

const (
	errSecSuccess      = 0
	errSecItemNotFound = -25300
	errSecDuplicate    = -25299
)

func accessCredential(ctx context.Context, service, account string) (string, error) {
	type result struct {
		secret string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		secret, err := readCredential(service, account)
		done <- result{secret, err}
	}()
	select {
	case r := <-done:
		return r.secret, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// readCredential reads a generic password through Security.framework. An item
// created by another tool (such as the `security` command line tool) is
// re-created so that it is owned by Famo's own code signature; the old item is
// readable only if the user approves the Keychain prompt.
func readCredential(service, account string) (string, error) {
	secret, owned, err := keychainRead(service, account)
	if err != nil {
		return "", fmt.Errorf("unable to read %q for account %q from macOS Keychain: %w", service, account, err)
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return "", fmt.Errorf("unable to read %q for account %q from macOS Keychain: empty item", service, account)
	}
	if !owned {
		if err := keychainMigrate(service, account, secret); err != nil {
			log.Printf("Keychain: could not migrate %q to Famo-owned item: %v", service, err)
		}
	}
	return secret, nil
}

func keychainMigrate(service, account, secret string) error {
	if err := keychainDelete(service, account); err != nil {
		return err
	}
	if err := keychainStore(service, account, secret); err != nil {
		// Never leave the user without the credential.
		if retry := keychainStore(service, account, secret); retry != nil {
			return fmt.Errorf("item deleted but could not be re-added; add it again: %w", retry)
		}
	}
	return nil
}

func keychainRead(service, account string) (secret string, owned bool, err error) {
	cs, ca := C.CString(service), C.CString(account)
	defer C.free(unsafe.Pointer(cs))
	defer C.free(unsafe.Pointer(ca))
	var out unsafe.Pointer
	var n C.size_t
	var o C.int
	if status := C.famo_keychain_read(cs, ca, &out, &n, &o); status != errSecSuccess {
		return "", false, osStatusError(status)
	}
	defer C.free(out)
	return C.GoStringN((*C.char)(out), C.int(n)), o == 1, nil
}

// keychainStore adds the item, or updates it if it already exists.
func keychainStore(service, account, secret string) error {
	cs, ca := C.CString(service), C.CString(account)
	defer C.free(unsafe.Pointer(cs))
	defer C.free(unsafe.Pointer(ca))
	b := []byte(secret)
	var p unsafe.Pointer
	if len(b) > 0 {
		p = unsafe.Pointer(&b[0])
	}
	status := C.famo_keychain_add(cs, ca, p, C.size_t(len(b)))
	if status == errSecDuplicate {
		status = C.famo_keychain_update(cs, ca, p, C.size_t(len(b)))
	}
	if status != errSecSuccess {
		return osStatusError(status)
	}
	return nil
}

func keychainDelete(service, account string) error {
	cs, ca := C.CString(service), C.CString(account)
	defer C.free(unsafe.Pointer(cs))
	defer C.free(unsafe.Pointer(ca))
	if status := C.famo_keychain_delete(cs, ca); status != errSecSuccess && status != errSecItemNotFound {
		return osStatusError(status)
	}
	return nil
}

func osStatusError(status C.OSStatus) error {
	msg := C.SecCopyErrorMessageString(status, nil)
	if msg == 0 {
		return fmt.Errorf("Security.framework error %d", int(status))
	}
	defer C.CFRelease(C.CFTypeRef(msg))
	buf := make([]byte, 256)
	if C.CFStringGetCString(msg, (*C.char)(unsafe.Pointer(&buf[0])), C.CFIndex(len(buf)), C.kCFStringEncodingUTF8) == 0 {
		return fmt.Errorf("Security.framework error %d", int(status))
	}
	return fmt.Errorf("%s (%d)", C.GoString((*C.char)(unsafe.Pointer(&buf[0]))), int(status))
}
