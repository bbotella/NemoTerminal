// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Read-only enumeration for the disposable installation test. Never
// creates an IOProc, requests permission, or selects a physical device.
#include <CoreAudio/CoreAudio.h>
#include <stdio.h>
#include <stdlib.h>
#include "Routes.h"

static AudioObjectPropertyAddress addr(UInt32 sel) {
    return (AudioObjectPropertyAddress){sel, kAudioObjectPropertyScopeGlobal, 0};
}
static bool readProperty(AudioObjectID id, UInt32 sel, UInt32 bytes, void *out) {
    AudioObjectPropertyAddress a = addr(sel);
    UInt32 n = bytes;
    return AudioObjectGetPropertyData(id, &a, 0, NULL, &n, out) == noErr && n == bytes;
}

static void describeText(AudioObjectID id, UInt32 prop, const char *name) {
    CFStringRef s = NULL;
    char value[192] = "(missing)";
    if (id && readProperty(id, prop, sizeof(s), &s) && s) {
        CFStringGetCString(s, value, sizeof(value), kCFStringEncodingUTF8);
        CFRelease(s);
    }
    printf(" %s=%s", name, value);
}

static void describe(AudioObjectID id, unsigned i) {
    AudioObjectID owner = 0, plugin = 0, stream = 0;
    UInt32 z = sizeof(plugin);
    AudioObjectPropertyAddress q = addr(kAudioHardwarePropertyTranslateBundleIDToPlugIn);
    CFStringRef bundle = CFSTR("org.nemoterminal.audio");
    AudioObjectGetPropertyData(kAudioObjectSystemObject, &q, sizeof(bundle), &bundle, &z, &plugin);
    readProperty(id, kAudioObjectPropertyOwner, sizeof(owner), &owner);
    printf("HAL device %u owner=%u plug-in=%u", i, (unsigned)owner, (unsigned)plugin);
    describeText(plugin, kAudioPlugInPropertyBundleID, "bundle");
    q = addr(kAudioPlugInPropertyTranslateUIDToDevice);
    CFStringRef uid = uidFor(i);
    AudioObjectID local = 0, all[DeviceCount] = {0};
    z = sizeof(local);
    OSStatus status = AudioObjectGetPropertyData(plugin, &q, sizeof(uid), &uid, &z, &local);
    printf(" systemID=%u resolvedID=%u status=%d", (unsigned)id, (unsigned)local, (int)status);
    q = addr(kAudioPlugInPropertyDeviceList);
    z = sizeof(all);
    if (AudioObjectGetPropertyData(plugin, &q, 0, NULL, &z, all) == noErr && z <= sizeof(all)) {
        printf(" devices=");
        for (unsigned j = 0; j < z/sizeof(AudioObjectID); ++j) printf("%u,", (unsigned)all[j]);
    }
    describeText(id, kAudioDevicePropertyModelUID, "model");
    describeText(id, kAudioDevicePropertyDeviceUID, "uid");
    q = addr(kAudioDevicePropertyStreams);
    q.mScope = inputSide(i) ? kAudioObjectPropertyScopeInput : kAudioObjectPropertyScopeOutput;
    AudioStreamBasicDescription fmt = {0};
    z = sizeof(stream);
    OSStatus e = AudioObjectGetPropertyData(id, &q, 0, NULL, &z, &stream);
    if (!e && stream) readProperty(stream, kAudioStreamPropertyVirtualFormat, sizeof(fmt), &fmt);
    printf(" stream=%u status=%d type=%x flags=%x channels=%u rate=%.0f bits=%u stride=%u\n",
           (unsigned)stream, (int)e, (unsigned)fmt.mFormatID, (unsigned)fmt.mFormatFlags,
           (unsigned)fmt.mChannelsPerFrame, fmt.mSampleRate, (unsigned)fmt.mBitsPerChannel,
           (unsigned)fmt.mBytesPerFrame);
}

int main(int argc, char **argv) {
    if (argc == 2 && !strcmp(argv[1], "default")) {
        AudioObjectID id = 0;
        if (!readProperty(kAudioObjectSystemObject, kAudioHardwarePropertyDefaultOutputDevice, sizeof(id), &id) || !id)
            return 0;
        CFStringRef uid;
        char value[1024];
        if (!readProperty(id, kAudioDevicePropertyDeviceUID, sizeof(uid), &uid)) return 1;
        if (!CFStringGetCString(uid, value, sizeof(value), kCFStringEncodingUTF8)) return 1;
        puts(value);
        CFRelease(uid);
        return 0;
    }
    AudioObjectPropertyAddress a = addr(kAudioHardwarePropertyDevices);
    UInt32 n;
    if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &a, 0, NULL, &n) != noErr) return 1;
    AudioObjectID *all = malloc(n);
    if (!all || !readProperty(kAudioObjectSystemObject, a.mSelector, n, all)) return 1;
    for (unsigned i = 0; i < DeviceCount; i++) {
        AudioObjectID id = kAudioObjectUnknown;
        CFStringRef uid = uidFor(i);
        UInt32 size = sizeof(id);
        a = addr(kAudioHardwarePropertyTranslateUIDToDevice);
        OSStatus e = AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, sizeof(uid), &uid, &size, &id);
        if (e || !id) { fprintf(stderr, "Device %u absent (status %d)\n", i, (int)e); return 1; }
        if (argc == 2 && !strcmp(argv[1], "details")) describe(id, i);
        bool listed = false;
        for (UInt32 j = 0; j < n/sizeof(*all); ++j) listed |= all[j] == id;
        if (listed == hiddenSide(i)) { fprintf(stderr, "Visibility mismatch for device %u\n", i); return 1; }
        Float64 rate;
        UInt32 type;
        if (!readProperty(id, kAudioDevicePropertyNominalSampleRate, sizeof(rate), &rate) ||
            rate != sampleRate(i) ||
            !readProperty(id, kAudioDevicePropertyTransportType, sizeof(type), &type) ||
            type != kAudioDeviceTransportTypeVirtual) return 1;
        printf("PASS device %u %s %s %.0f Hz\n", i, listed ? "visible" : "hidden",
               inputSide(i) ? "input" : "output", rate);
    }
    free(all);
    return 0;
}
