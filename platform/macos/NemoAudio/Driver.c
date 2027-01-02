// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// An AudioServerPlugIn with four fixed, single-stream devices. Each public
// device shares a clock and a bounded queue with one hidden device. The
// audio server mixes clients of the public output and fans out public input.
#include <CoreAudio/AudioServerPlugIn.h>
#include <CoreFoundation/CFPlugInCOM.h>
#include <mach/mach_time.h>
#include "Routes.h"

typedef AudioServerPlugInDriverRef Driver;
typedef AudioObjectID ID;
typedef AudioObjectPropertyAddress Address;
typedef AudioServerPlugInClientInfo Client;
typedef AudioServerPlugInIOCycleInfo Cycle;

enum { Plugin = kAudioObjectPlugInObject, FirstDevice = 2,
       EndID = FirstDevice + 2 * DeviceCount, StampPeriod = 12000 };
static inline ID device(unsigned i) { return FirstDevice + 2*i; }
static inline ID stream(unsigned i) { return device(i)+1; }
static inline bool valid(ID id) { return id >= Plugin && id < EndID; }
static inline bool isDevice(ID id) { return valid(id) && !(id & 1); }
static inline bool isStream(ID id) { return id != Plugin && valid(id) && (id & 1); }
static inline unsigned indexOf(ID id) { return (id - FirstDevice) / 2; }

static AudioServerPlugInDriverInterface methods;
static AudioServerPlugInDriverInterface *driver = &methods;
static AudioServerPlugInHostRef host;
static atomic_uint references;
static atomic_uint running[DeviceCount];
static atomic_bool active[DeviceCount];
static AudioRing routes[2];
static UInt64 epochHost;
static Float64 ticksPerSecond;

static ULONG retain(void *ref) {
    return ref == &driver ? atomic_fetch_add(&references, 1) + 1 : 0;
}

static ULONG release(void *ref) {
    if (ref != &driver) return 0;
    unsigned n = atomic_load(&references);
    while (n && !atomic_compare_exchange_weak(&references, &n, n-1)) {}
    return n ? n-1 : 0; // the driver itself has static lifetime
}

static HRESULT query(void *ref, REFIID iid, LPVOID *result) {
    if (!result) return E_POINTER;
    *result = NULL;
    if (ref != &driver) return E_NOINTERFACE;
    CFUUIDRef id = CFUUIDCreateFromUUIDBytes(NULL, iid);
    bool ok = CFEqual(id, IUnknownUUID) || CFEqual(id, kAudioServerPlugInDriverInterfaceUUID);
    CFRelease(id);
    if (!ok) return E_NOINTERFACE;
    retain(ref);
    *result = ref;
    return S_OK;
}

__attribute__((visibility("default")))
void *NemoAudioFactory(CFAllocatorRef allocator, CFUUIDRef type) {
    if (!type || !CFEqual(type, kAudioServerPlugInTypeUUID)) return NULL;
    retain(&driver);
    return &driver;
}

static OSStatus initialize(Driver ref, AudioServerPlugInHostRef h) {
    if (ref != &driver || !h) return kAudioHardwareBadObjectError;
    host = h;
    mach_timebase_info_data_t base;
    if (mach_timebase_info(&base) != KERN_SUCCESS || !base.numer || !base.denom)
        return kAudioHardwareUnspecifiedError;
    ticksPerSecond = 1.0e9 * base.denom / base.numer;
    epochHost = mach_absolute_time();
    for (unsigned i = 0; i < DeviceCount; i++) atomic_store(&active[i], true);
    return noErr;
}

static OSStatus create(Driver ref, CFDictionaryRef desc, const Client *client, ID *id) {
    return kAudioHardwareUnsupportedOperationError;
}
static OSStatus destroy(Driver ref, ID id) { return kAudioHardwareUnsupportedOperationError; }
static OSStatus clientChange(Driver ref, ID id, const Client *client) {
    return ref == &driver && isDevice(id) && client ? noErr : kAudioHardwareBadObjectError;
}
static OSStatus configuration(Driver ref, ID id, UInt64 action, void *details) {
    return kAudioHardwareUnsupportedOperationError; // no dynamic configuration
}

static CFStringRef deviceName(unsigned i) {
    switch (i) {
    case Microphone:     return CFSTR("Nemo Microphone");
    case MicrophoneFeed: return CFSTR("Nemo Microphone Feed");
    case Speaker:        return CFSTR("Nemo Speaker");
    default:             return CFSTR("Nemo Speaker Tap");
    }
}

// One property descriptor serves HasProperty, the size query and the
// actual read. CF objects gain a caller-owned reference only on a read.
typedef struct {
    union {
        UInt32 word;
        Float64 number;
        CFStringRef text;
        ID ids[DeviceCount];
        AudioValueRange range;
        AudioStreamBasicDescription format;
        AudioStreamRangedDescription offered;
    } data;
    UInt32 size;
    bool string, array, writable;
} Value;

static Value word(UInt32 v) {
    return (Value){.size = sizeof(v), .data.word = v};
}
static Value stringValue(CFStringRef s) {
    return (Value){.size = sizeof(s), .string = true, .data.text = s};
}
static Value list(unsigned n, ID base, unsigned stride) {
    Value v = {.size = (UInt32)(n*sizeof(ID)), .array = true};
    for (unsigned k = 0; k < n; k++) v.data.ids[k] = base + k*stride;
    return v;
}

static bool describes(ID id, const Address *a, UInt32 qs, const void *q, Value *v) {
    if (!valid(id) || !a || a->mElement != kAudioObjectPropertyElementMain) return false;
    bool plug = id == Plugin, dev = isDevice(id);
    unsigned i = plug ? 0 : indexOf(id);
    bool global = a->mScope == kAudioObjectPropertyScopeGlobal;
    bool input = a->mScope == kAudioObjectPropertyScopeInput;
    bool output = a->mScope == kAudioObjectPropertyScopeOutput;
    bool same = inputSide(i) ? input : output;
    if (!global && (!dev || !(input || output))) return false;
    UInt32 s = a->mSelector;
    switch (s) {
    case kAudioObjectPropertyBaseClass: *v = word(kAudioObjectClassID); return true;
    case kAudioObjectPropertyClass:
        *v = word(plug ? kAudioPlugInClassID : dev ? kAudioDeviceClassID : kAudioStreamClassID);
        return true;
    case kAudioObjectPropertyOwner:
        *v = word(plug ? kAudioObjectUnknown : dev ? Plugin : device(i));
        return true;
    case kAudioObjectPropertyManufacturer: *v = stringValue(CFSTR("Nemo Terminal")); return true;
    case kAudioObjectPropertyName:
        *v = stringValue(plug ? CFSTR("Nemo Audio") : deviceName(i)); return true;
    case kAudioObjectPropertyModelName: *v = stringValue(CFSTR("Nemo Audio")); return true;
    case kAudioObjectPropertyOwnedObjects: {
        UInt32 cls = kAudioObjectClassID;
        if (qs == sizeof(cls) && q) memcpy(&cls, q, qs);
        bool match = cls == kAudioObjectClassID || cls == kAudioObjectClassIDWildcard ||
                     cls == (plug ? kAudioDeviceClassID : kAudioStreamClassID);
        *v = plug ? list(match ? DeviceCount : 0, FirstDevice, 2)
                  : list(dev && match && (global || same), stream(i), 0);
        return true;
    }
    default: break;
    }
    if (plug) {
        switch (s) {
        case kAudioPlugInPropertyBundleID: *v = stringValue(CFSTR("org.nemoterminal.audio")); break;
        case kAudioPlugInPropertyResourceBundle: *v = stringValue(CFSTR("")); break;
        case kAudioPlugInPropertyDeviceList: *v = list(DeviceCount, FirstDevice, 2); break;
        case kAudioPlugInPropertyBoxList:
        case kAudioPlugInPropertyClockDeviceList: *v = list(0, 0, 0); break;
        case kAudioPlugInPropertyTranslateUIDToDevice:
        case kAudioPlugInPropertyTranslateUIDToClockDevice:
        case kAudioPlugInPropertyTranslateUIDToBox: {
            *v = word(kAudioObjectUnknown);
            if (s != kAudioPlugInPropertyTranslateUIDToDevice || !q || qs != sizeof(CFStringRef)) break;
            CFStringRef name;
            memcpy(&name, q, qs);
            if (!name || CFGetTypeID(name) != CFStringGetTypeID()) break;
            for (unsigned j = 0; j < DeviceCount; ++j) {
                if (CFEqual(name, uidFor(j))) { *v = word(device(j)); break; }
            }
            break;
        }
        default: return false;
        }
        return true;
    }
    Float64 rate = sampleRate(i);
    AudioValueRange range = {rate, rate};
    if (dev) {
        switch (s) {
        case kAudioDevicePropertyDeviceUID: *v = stringValue(uidFor(i)); break;
        case kAudioDevicePropertyModelUID: *v = stringValue(CFSTR("org.nemoterminal.audio.v1")); break;
        case kAudioDevicePropertyTransportType: *v = word(kAudioDeviceTransportTypeVirtual); break;
        case kAudioDevicePropertyRelatedDevices: *v = list(1, id, 0); break;
        case kAudioDevicePropertyDeviceIsAlive:
        case kAudioDevicePropertyClockIsStable: *v = word(1); break;
        case kAudioDevicePropertyDeviceIsRunning: *v = word(atomic_load(&running[i]) != 0); break;
        case kAudioDevicePropertyIsHidden: *v = word(hiddenSide(i)); break;
        case kAudioDevicePropertyStreams: *v = list(global || same, stream(i), 0); break;
        case kAudioDevicePropertyDeviceCanBeDefaultDevice:
            *v = word(same && !hiddenSide(i)); break;
        case kAudioDevicePropertyDeviceCanBeDefaultSystemDevice:
        case kAudioDevicePropertyLatency:
        case kAudioDevicePropertySafetyOffset:
        case kAudioDevicePropertyClockDomain: *v = word(0); break;
        case kAudioDevicePropertyClockAlgorithm: *v = word(kAudioDeviceClockAlgorithmRaw); break;
        case kAudioObjectPropertyControlList: *v = list(0, 0, 0); break;
        case kAudioDevicePropertyNominalSampleRate:
            *v = (Value){.size = sizeof(rate), .data.number = rate, .writable = true}; break;
        case kAudioDevicePropertyAvailableNominalSampleRates:
            *v = (Value){.size = sizeof(range), .data.range = range}; break;
        case kAudioDevicePropertyZeroTimeStampPeriod: *v = word(StampPeriod); break;
        case kAudioDevicePropertyPreferredChannelsForStereo:
            if (!same || channels(i) != 2) return false;
            *v = list(2, 1, 1); v->array = false; break;
        default: return false;
        }
        return true;
    }
    switch (s) {
    case kAudioStreamPropertyIsActive:
        *v = word(atomic_load(&active[i])); v->writable = true; break;
    case kAudioStreamPropertyDirection: *v = word(inputSide(i)); break;
    case kAudioStreamPropertyTerminalType:
        *v = word(hiddenSide(i) ? kAudioStreamTerminalTypeLine :
                  i == Microphone ? kAudioStreamTerminalTypeMicrophone : kAudioStreamTerminalTypeSpeaker);
        break;
    case kAudioStreamPropertyStartingChannel: *v = word(1); break;
    case kAudioStreamPropertyLatency: *v = word(0); break;
    case kAudioStreamPropertyVirtualFormat:
    case kAudioStreamPropertyPhysicalFormat:
        *v = (Value){.size = sizeof(AudioStreamBasicDescription), .data.format = nativeFormat(i),
                     .writable = true}; break;
    case kAudioStreamPropertyAvailableVirtualFormats:
    case kAudioStreamPropertyAvailablePhysicalFormats:
        *v = (Value){.size = sizeof(AudioStreamRangedDescription), .data.offered = {nativeFormat(i), range}};
        break;
    default: return false;
    }
    return true;
}

static Boolean has(Driver ref, ID id, pid_t pid, const Address *a) {
    Value value;
    return ref == &driver && describes(id, a, 0, NULL, &value);
}
static OSStatus property(Driver ref, ID id, const Address *a, UInt32 qs, const void *q, Value *v) {
    if (ref != &driver || !valid(id)) return kAudioHardwareBadObjectError;
    return describes(id, a, qs, q, v) ? noErr : kAudioHardwareUnknownPropertyError;
}
static OSStatus canSet(Driver ref, ID id, pid_t pid, const Address *a, Boolean *out) {
    Value v;
    OSStatus e = property(ref, id, a, 0, NULL, &v);
    if (!e) *out = v.writable;
    return e;
}
static OSStatus getSize(Driver ref, ID id, pid_t pid, const Address *a, UInt32 qs,
                        const void *q, UInt32 *out) {
    Value v;
    OSStatus e = property(ref, id, a, qs, q, &v);
    if (!e) *out = v.size;
    return e;
}
static OSStatus get(Driver ref, ID id, pid_t pid, const Address *a, UInt32 qs, const void *q,
                    UInt32 space, UInt32 *used, void *out) {
    *used = 0;
    Value v;
    OSStatus e = property(ref, id, a, qs, q, &v);
    if (e) return e;
    if (space < v.size) {
        if (!v.array) return kAudioHardwareBadPropertySizeError;
        v.size = space - space % sizeof(ID);
    }
    if (!v.size) return noErr;
    if (!out) return kAudioHardwareIllegalOperationError;
    if (v.string) CFRetain(v.data.text);
    memcpy(out, &v.data, v.size);
    *used = v.size;
    return noErr;
}
static OSStatus set(Driver ref, ID id, pid_t pid, const Address *a, UInt32 qs, const void *q,
                    UInt32 size, const void *data) {
    Value v;
    OSStatus e = property(ref, id, a, qs, q, &v);
    if (e) return e;
    if (!v.writable) return kAudioHardwareUnsupportedOperationError;
    if (!data || size != v.size) return kAudioHardwareBadPropertySizeError;
    if (isStream(id) && a->mSelector == kAudioStreamPropertyIsActive) {
        unsigned i = indexOf(id);
        UInt32 enabled;
        memcpy(&enabled, data, size);
        bool desired = enabled != 0;
        if (atomic_exchange(&active[i], desired) != desired) {
            atomic_fetch_add(&routes[i/2].epoch, 1);
            if (host && host->PropertiesChanged) host->PropertiesChanged(host, id, 1, a);
        }
        return noErr;
    }
    // Nominal rate, physical format and virtual format have a single choice.
    return memcmp(&v.data, data, size) ? kAudioDeviceUnsupportedFormatError : noErr;
}

static OSStatus start(Driver ref, ID id, UInt32 client) {
    if (ref != &driver || !isDevice(id)) return kAudioHardwareBadDeviceError;
    const unsigned i = indexOf(id);
    unsigned n = atomic_load(&running[i]);
    do {
        if ((n && hiddenSide(i)) || n == UINT32_MAX) return kAudioHardwareIllegalOperationError;
    } while (!atomic_compare_exchange_weak(&running[i], &n, n+1));
    if (!n) atomic_fetch_add(&routes[i/2].epoch, 1);
    return noErr;
}
static OSStatus stop(Driver ref, ID id, UInt32 client) {
    if (ref != &driver || !isDevice(id)) return kAudioHardwareBadDeviceError;
    const unsigned i = indexOf(id);
    unsigned n = atomic_load(&running[i]);
    do {
        if (!n) return kAudioHardwareNotRunningError;
    } while (!atomic_compare_exchange_weak(&running[i], &n, n-1));
    if (n == 1) atomic_fetch_add(&routes[i/2].epoch, 1);
    return noErr;
}

// One continuous host timebase for all four devices. Multiplying the
// integer period index avoids an accumulated fractional-tick error.
static OSStatus stamp(Driver ref, ID id, UInt32 client, Float64 *sample, UInt64 *when, UInt64 *seed) {
    if (ref != &driver || !isDevice(id)) return kAudioHardwareBadDeviceError;
    if (!ticksPerSecond) return kAudioHardwareNotRunningError;
    const Float64 ticks = ticksPerSecond * StampPeriod / sampleRate(indexOf(id));
    const UInt64 periods = (UInt64)((mach_absolute_time() - epochHost) / ticks);
    *sample = (Float64)periods * StampPeriod;
    *when = epochHost + (UInt64)(periods * ticks);
    *seed = 1;
    return noErr;
}

static UInt32 operation(unsigned i) {
    return inputSide(i) ? kAudioServerPlugInIOOperationReadInput : kAudioServerPlugInIOOperationWriteMix;
}
static OSStatus will(Driver ref, ID id, UInt32 client, UInt32 op, Boolean *perform, Boolean *inPlace) {
    if (ref != &driver || !isDevice(id)) return kAudioHardwareBadDeviceError;
    *perform = op == operation(indexOf(id));
    *inPlace = true;
    return noErr;
}
static OSStatus boundary(Driver ref, ID id, UInt32 client, UInt32 op, UInt32 n, const Cycle *cycle) {
    return ref == &driver && isDevice(id) ? noErr : kAudioHardwareBadDeviceError;
}
static OSStatus transfer(Driver ref, ID id, ID sid, UInt32 client, UInt32 op, UInt32 count,
                         const Cycle *cycle, void *buffer, void *secondary) {
    if (ref != &driver || !isDevice(id)) return kAudioHardwareBadDeviceError;
    unsigned i = indexOf(id), ch = channels(i);
    if (sid != stream(i)) return kAudioHardwareBadObjectError;
    if (op != operation(i)) return kAudioHardwareUnsupportedOperationError;
    if (!count) return noErr;
    if (!buffer) return kAudioHardwareIllegalOperationError;
    AudioRing *q = &routes[i/2];
    unsigned epoch = atomic_load(&q->epoch);
    if (!atomic_load(&running[i]) || !atomic_load(&running[i^1]) ||
        !atomic_load(&active[i]) || !atomic_load(&active[i^1])) {
        if (inputSide(i)) memset(buffer, 0, (size_t)count * ch * sizeof(Float32));
        return noErr;
    }
    if (inputSide(i)) {
        dequeue(q, epoch, buffer, count, ch);
        if (epoch != atomic_load(&q->epoch))
            memset(buffer, 0, (size_t)count * ch * sizeof(Float32));
    } else {
        enqueue(q, epoch, buffer, count, ch);
    }
    return noErr;
}

static AudioServerPlugInDriverInterface methods = {
    .QueryInterface = query, .AddRef = retain, .Release = release,
    .Initialize = initialize, .CreateDevice = create, .DestroyDevice = destroy,
    .AddDeviceClient = clientChange, .RemoveDeviceClient = clientChange,
    .PerformDeviceConfigurationChange = configuration, .AbortDeviceConfigurationChange = configuration,
    .HasProperty = has, .IsPropertySettable = canSet, .GetPropertyDataSize = getSize,
    .GetPropertyData = get, .SetPropertyData = set,
    .StartIO = start, .StopIO = stop, .GetZeroTimeStamp = stamp,
    .WillDoIOOperation = will, .BeginIOOperation = boundary, .DoIOOperation = transfer,
    .EndIOOperation = boundary
};
