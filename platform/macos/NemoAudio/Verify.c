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
