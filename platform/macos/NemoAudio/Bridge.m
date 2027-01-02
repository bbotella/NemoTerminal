// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Out-of-process PCM adapter. Only "access" may request user consent.
// The CLI never opens a default input or output device.
#import <AVFoundation/AVFoundation.h>
#include <errno.h>
#include <poll.h>
#include <stdio.h>
#include <unistd.h>
#include "PCM.h"

typedef AudioObjectID ID;
static PipeState state;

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

static int accessRequest(void) {
    AVAuthorizationStatus s = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
    if (s == AVAuthorizationStatusNotDetermined) {
        dispatch_semaphore_t done = dispatch_semaphore_create(0);
        [AVCaptureDevice requestAccessForMediaType:AVMediaTypeAudio completionHandler:^(BOOL granted) {
            dispatch_semaphore_signal(done);
        }];
        while (dispatch_semaphore_wait(done, DISPATCH_TIME_NOW))
            CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.05, true);
        s = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
    }
    BOOL ok = s == AVAuthorizationStatusAuthorized;
    puts(ok ? "granted" : "denied");
    return ok ? 0 : 1;
}

// Wait off the real-time thread, and stop if a device disappears.
static bool live(void) {
    static unsigned seen;
    static time_t last;
    unsigned n = atomic_load(&state.heartbeat);
    time_t now = time(NULL);
    if (!last || n != seen) { seen = n; last = now; }
    return !atomic_load(&state.failed) && now - last < 5;
}
static bool feed(void) {
    int16_t data[320];
    Float32 samples[320];
    unsigned odd = 0;
    struct pollfd fd = {STDIN_FILENO, POLLIN, 0};
    while (live()) {
        int ready = poll(&fd, 1, 200);
        if (!ready || (ready < 0 && errno == EINTR)) continue;
        if (ready < 0) return false;
        ssize_t n = read(STDIN_FILENO, (char *)data + odd, sizeof(data)-odd);
        if (n < 0 && errno == EINTR) continue;
        if (n < 0) return false;
        if (!n) {
            if (odd) return false;
            while (queueSize(&state.ring) && live()) usleep(2000);
            // Give the paired input time to take the final output quantum.
            usleep(80000);
            return live();
        }
        n += odd;
        unsigned frames = (unsigned)n / 2;
        for (unsigned j = 0; j < frames; j++) samples[j] = toFloat(data[j]);
        odd = n % 2;
        if (odd) ((char *)data)[0] = ((char *)data)[n-1];
        for (unsigned sent = 0; sent < frames && live();) {
            sent += enqueue(&state.ring, 0, samples+sent, frames-sent, 1);
            if (sent < frames) usleep(2000);
        }
    }
    return false;
}
static bool tap(void) {
    Float32 samples[1920];
    int16_t pcm[1920];
    while (live()) {
        unsigned n = dequeue(&state.ring, 0, samples, 960, 2);
        if (!n) { usleep(2000); continue; }
        for (unsigned j = 0; j < 2*n; ++j) pcm[j] = toPCM(samples[j]);
        for (size_t pos = 0; pos < n*4;) {
            ssize_t written = write(STDOUT_FILENO, (const char *)pcm+pos, n*4-pos);
            if (written < 0 && errno == EINTR) continue;
            if (written <= 0) return false;
            pos += written;
        }
    }
    return false;
}

static int run(int argc, char **argv) {
    if (argc == 2 && !strcmp(argv[1], "access")) return accessRequest();
    if (argc != 3 || (strcmp(argv[2], "mic") && strcmp(argv[2], "speaker"))) return 2;
    bool mic = !strcmp(argv[2], "mic"), probe = !strcmp(argv[1], "probe");
    if (!probe && strcmp(argv[1], "stream")) return 2;
    state.index = mic ? MicrophoneFeed : SpeakerTap;
    ID front = resolve(state.index ^ 1), back = resolve(state.index);
    FILE *status = probe ? stdout : stderr;
    if (!front || !back) {
        fputs("driver_inactive\n", status);
        return 1;
    }
    if (!mic && [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio] != AVAuthorizationStatusAuthorized) {
        fputs("permission_required\n", status);
        return 1;
    }
    if (probe) {
        UInt32 running = 0;
        if (!fetch(front, kAudioDevicePropertyDeviceIsRunningSomewhere, kAudioObjectPropertyScopeGlobal,
                   sizeof(running), &running)) return 1;
        puts(running ? "active" : "ready");
        return 0;
    }
    AudioDeviceIOProcID token;
    if (AudioDeviceCreateIOProcID(back, audioIO, &state, &token) != noErr) {
        fputs("driver_inactive\n", stderr);
        return 1;
    }
    if (AudioDeviceStart(back, token) != noErr) {
        AudioDeviceDestroyIOProcID(back, token);
        fputs("busy\n", stderr);
        return 1;
    }
    fputs("ready\n", stderr);
    fflush(stderr);
    bool done = mic ? feed() : tap();
    AudioDeviceStop(back, token);
    AudioDeviceDestroyIOProcID(back, token);
    return done ? 0 : 1;
}
int main(int argc, char **argv) {
    @autoreleasepool { return run(argc, argv); }
}
