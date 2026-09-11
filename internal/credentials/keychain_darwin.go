//go:build darwin && cgo

package credentials

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>
#include <string.h>

// The file-based Keychain is suitable for an unsigned local command-line tool.
// Every operation is scoped to class + service + exact account.
static CFMutableDictionaryRef query(const char *service, const char *account) {
 CFMutableDictionaryRef q=CFDictionaryCreateMutable(NULL,0,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 CFStringRef s=CFStringCreateWithCString(NULL,service,kCFStringEncodingUTF8);
 CFStringRef a=CFStringCreateWithCString(NULL,account,kCFStringEncodingUTF8);
 CFDictionarySetValue(q,kSecClass,kSecClassGenericPassword);
 CFDictionarySetValue(q,kSecAttrService,s);
 CFDictionarySetValue(q,kSecAttrAccount,a);
 CFRelease(s); CFRelease(a);
 return q;
}
static OSStatus read_secret(const char *service,const char *account,void **out,int *length) {
 CFMutableDictionaryRef q=query(service,account);
 CFDictionarySetValue(q,kSecReturnData,kCFBooleanTrue);
 CFDictionarySetValue(q,kSecMatchLimit,kSecMatchLimitOne);
 CFTypeRef result=NULL;
 OSStatus status=SecItemCopyMatching(q,&result);
 CFRelease(q);
 if(status==errSecSuccess) {
  if(result==NULL || CFGetTypeID(result)!=CFDataGetTypeID()) {status=errSecDecode;}
  else {
   CFIndex size=CFDataGetLength((CFDataRef)result);
   if(size<1 || size>65536) {status=errSecDecode;}
   else {
    *out=malloc((size_t)size);
    if(*out==NULL) {status=errSecAllocate;}
    else {memcpy(*out,CFDataGetBytePtr((CFDataRef)result),(size_t)size);*length=(int)size;}
   }
  }
 }
 if(result!=NULL) CFRelease(result);
 return status;
}
static OSStatus write_secret(const char *service,const char *account,const void *secret,int length) {
 CFMutableDictionaryRef q=query(service,account);
 CFDataRef data=CFDataCreate(NULL,secret,length);
 const void *keys[]={kSecValueData};const void *values[]={data};
 CFDictionaryRef changes=CFDictionaryCreate(NULL,keys,values,1,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 OSStatus status=SecItemUpdate(q,changes);
 if(status==errSecItemNotFound) {
  CFMutableDictionaryRef add=CFDictionaryCreateMutableCopy(NULL,0,q);
  CFDictionarySetValue(add,kSecValueData,data);
  status=SecItemAdd(add,NULL);
  CFRelease(add);
  // Another process may have created the same item after the missing result.
  if(status==errSecDuplicateItem) status=SecItemUpdate(q,changes);
 }
 CFRelease(changes); CFRelease(data); CFRelease(q);
 return status;
}
static OSStatus delete_secret(const char *service,const char *account) {
 CFMutableDictionaryRef q=query(service,account);
 OSStatus status=SecItemDelete(q); CFRelease(q); return status;
}
static void wipe_free(void *value,int length) {
 if(value!=NULL) {memset_s(value,(size_t)length,0,(size_t)length);free(value);}
}
*/
import "C"
import "unsafe"

type nativeBackend struct{}

// NewKeychain returns a store scoped to Service. Construction does not access
// Keychain; the first operation may prompt through macOS Security.framework.
func NewKeychain() (SecretStore, error) { return &keychainStore{backend: nativeBackend{}}, nil }

func nativeStrings(id string) (*C.char, *C.char, func()) {
	service, account := C.CString(Service), C.CString(id)
	return service, account, func() { C.free(unsafe.Pointer(service)); C.free(unsafe.Pointer(account)) }
}
func (nativeBackend) get(id string) ([]byte, int32) {
	service, account, release := nativeStrings(id)
	defer release()
	var value unsafe.Pointer
	var length C.int
	status := C.read_secret(service, account, &value, &length)
	defer C.wipe_free(value, length)
	if status != 0 {
		return nil, int32(status)
	}
	return C.GoBytes(value, length), 0
}
func (nativeBackend) set(id string, secret []byte) int32 {
	service, account, release := nativeStrings(id)
	defer release()
	// CFDataCreate copies synchronously; no Go pointer survives this call.
	return int32(C.write_secret(service, account, unsafe.Pointer(&secret[0]), C.int(len(secret))))
}
func (nativeBackend) remove(id string) int32 {
	service, account, release := nativeStrings(id)
	defer release()
	return int32(C.delete_secret(service, account))
}
