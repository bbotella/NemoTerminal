// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

#ifndef NEMO_DEVICES_H
#define NEMO_DEVICES_H

#include <CoreAudio/CoreAudio.h>
#include "Routes.h"

typedef AudioObjectID ID;

static bool fetch(ID obj, UInt32 selector, UInt32 scope, UInt32 size, void *value) {
    AudioObjectPropertyAddress a = {selector, scope, kAudioObjectPropertyElementMain};
    UInt32 n = size;
    return AudioObjectGetPropertyData(obj, &a, 0, NULL, &n, value) == noErr && n == size;
}
static ID translate(ID object, UInt32 selector, CFStringRef uid) {
    AudioObjectPropertyAddress a = {selector, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
    ID id = kAudioObjectUnknown;
    UInt32 size = sizeof(id);
    OSStatus e = AudioObjectGetPropertyData(object, &a, sizeof(uid), &uid, &size, &id);
    return e == noErr && size == sizeof(id) ? id : kAudioObjectUnknown;
}
static bool matches(ID id, UInt32 selector, CFStringRef expected) {
    CFStringRef value = NULL;
    if (!fetch(id, selector, kAudioObjectPropertyScopeGlobal, sizeof(value), &value) || !value)
        return false;
    bool ok = CFEqual(value, expected);
    CFRelease(value);
    return ok;
}

// Core Audio owns the system-facing device objects. Resolve the plug-in
// by bundle ID, then cross-check the system UID against that plug-in's
// own translation or device list. Hidden endpoints are absent from the
// global device list.
static bool provides(ID plugin, ID id, CFStringRef uid) {
    if (!plugin || !id) return false;
    ID local = translate(plugin, kAudioPlugInPropertyTranslateUIDToDevice, uid);
    if (local) return local == id;
    ID all[DeviceCount];
    AudioObjectPropertyAddress a = {kAudioPlugInPropertyDeviceList, kAudioObjectPropertyScopeGlobal, 0};
    UInt32 n = sizeof(all);
    if (AudioObjectGetPropertyData(plugin, &a, 0, NULL, &n, all) != noErr ||
        n > sizeof(all) || n % sizeof(ID)) return false;
    for (unsigned j = 0; j < n/sizeof(ID); ++j) if (all[j] == id) return true;
    return false;
}
static ID resolve(unsigned i) {
    ID plugin = translate(kAudioObjectSystemObject, kAudioHardwarePropertyTranslateBundleIDToPlugIn,
                          CFSTR("org.nemoterminal.audio"));
    ID id = translate(kAudioObjectSystemObject, kAudioHardwarePropertyTranslateUIDToDevice, uidFor(i)), sid;
    UInt32 type;
    UInt32 global = kAudioObjectPropertyScopeGlobal;
    UInt32 scope = inputSide(i) ? kAudioObjectPropertyScopeInput : kAudioObjectPropertyScopeOutput;
    AudioStreamBasicDescription fmt;
    if (!provides(plugin, id, uidFor(i)) ||
        !matches(id, kAudioDevicePropertyDeviceUID, uidFor(i)) ||
        !matches(id, kAudioDevicePropertyModelUID, CFSTR("org.nemoterminal.audio.v1")) ||
        !fetch(id, kAudioDevicePropertyTransportType, global, sizeof(type), &type) ||
        type != kAudioDeviceTransportTypeVirtual ||
        !fetch(id, kAudioDevicePropertyStreams, scope, sizeof(sid), &sid) ||
        !fetch(sid, kAudioStreamPropertyVirtualFormat, global, sizeof(fmt), &fmt) ||
        fmt.mFormatID != kAudioFormatLinearPCM || fmt.mSampleRate != sampleRate(i) ||
        fmt.mChannelsPerFrame != channels(i) || fmt.mBitsPerChannel != 32 ||
        fmt.mBytesPerFrame != channels(i)*sizeof(Float32) ||
        (fmt.mFormatFlags & (kAudioFormatFlagIsFloat | kAudioFormatFlagIsBigEndian |
                             kAudioFormatFlagIsNonInterleaved)) != kAudioFormatFlagIsFloat)
        return kAudioObjectUnknown;
    return id;
}

#endif
