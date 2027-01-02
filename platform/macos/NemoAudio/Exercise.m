// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// A client of the two public virtual devices, only for the disposable
// installation test. Match fixed samples in memory, never save the input.
#import <AVFoundation/AVFoundation.h>
#include <math.h>
#include <poll.h>
#include <stdio.h>
#include <unistd.h>
#include "Devices.h"

typedef struct {
    ID id;
    AudioDeviceIOProcID token;
    unsigned index;
    atomic_uint frames, first, last;
    atomic_bool bad;
} Client;

static OSStatus check(ID id, const AudioTimeStamp *now, const AudioBufferList *in,
                      const AudioTimeStamp *it, AudioBufferList *out, const AudioTimeStamp *ot,
                      void *context) {
    Client *c = context;
    bool mic = c->index == Microphone;
    const AudioBufferList *list = mic ? in : out;
    unsigned ch = channels(c->index);
    if (c->id != id || !list || list->mNumberBuffers != 1 ||
        list->mBuffers[0].mNumberChannels != ch ||
        list->mBuffers[0].mDataByteSize % (ch * sizeof(Float32))) {
        atomic_store(&c->bad, true);
        return noErr;
    }
    Float32 *b = list->mBuffers[0].mData;
    if (!b) return noErr;
    unsigned n = list->mBuffers[0].mDataByteSize / (ch * sizeof(Float32));
    unsigned base = atomic_fetch_add(&c->frames, n);
    if (mic) {
        unsigned first = 0, last = 0;
        for (unsigned j = 0; j < n; ++j) {
            Float32 sample = fabsf(b[j]);
            first += fabsf(sample - 0.125f) < 0.0001f;
            last += fabsf(sample - 0.25f) < 0.0001f;
        }
        atomic_fetch_add(&c->first, first);
        atomic_fetch_add(&c->last, last);
    } else {
        for (unsigned j = 0; j < n; ++j) {
            Float32 v = (base+j) & 128u ? 0.0625f : -0.0625f;
            b[2*j] = v;
            b[2*j+1] = -3*v;
        }
    }
    return noErr;
}

static bool begin(Client *c, unsigned index) {
    c->index = index;
    c->id = resolve(index);
    if (!c->id || !resolve(index ^ 1)) return false;
    OSStatus e = AudioDeviceCreateIOProcID(c->id, check, c, &c->token);
    if (e == noErr) e = AudioDeviceStart(c->id, c->token);
    if (e != noErr) fprintf(stderr, "Cannot start virtual side %u (status %d)\n", index, (int)e);
    return e == noErr;
}

static void end(Client *c) {
    AudioDeviceStop(c->id, c->token);
    AudioDeviceDestroyIOProcID(c->id, c->token);
}

int main(void) {
    @autoreleasepool {
        const char *runner = getenv("NEMO_RUNNER_TYPE");
        if (!runner || strcmp(runner, "github-hosted")) return 2;
        if ([AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio] != AVAuthorizationStatusAuthorized)
            return 77;
        Client mic = {0}, speaker = {0};
        if (!begin(&mic, Microphone)) return 1;
        if (!begin(&speaker, Speaker)) { end(&mic); return 1; }
        puts("ready");
        fflush(stdout);
        struct pollfd fd = {STDIN_FILENO, POLLIN, 0};
        int done = poll(&fd, 1, 20000);
        end(&speaker);
        end(&mic);
        unsigned first = atomic_load(&mic.first), last = atomic_load(&mic.last);
        printf("Virtual microphone received %u first and %u final test frames in %u input frames\n",
               first, last, atomic_load(&mic.frames));
        printf("Virtual speaker wrote %u stereo frames\n", atomic_load(&speaker.frames));
        return done > 0 && !atomic_load(&mic.bad) && !atomic_load(&speaker.bad) &&
               first >= 12000 && last >= 3000 && atomic_load(&speaker.frames) >= 48000 ? 0 : 1;
    }
}
