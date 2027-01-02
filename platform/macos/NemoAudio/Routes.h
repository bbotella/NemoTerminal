// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

#ifndef NEMO_ROUTES_H
#define NEMO_ROUTES_H

#include <CoreAudio/CoreAudioTypes.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdatomic.h>
#include <stdbool.h>
#include <stdint.h>
#include <string.h>

// The ordinary devices and the two private sides of the patch cables.
// The server resolves only the latter by UID, never a system default.
enum { Microphone, MicrophoneFeed, Speaker, SpeakerTap, DeviceCount };
static inline CFStringRef uidFor(unsigned i) {
    switch (i) {
    case Microphone:     return CFSTR("org.nemoterminal.audio.microphone");
    case MicrophoneFeed: return CFSTR("org.nemoterminal.audio.feed");
    case Speaker:        return CFSTR("org.nemoterminal.audio.speaker");
    case SpeakerTap:     return CFSTR("org.nemoterminal.audio.tap");
    default:             return NULL;
    }
}

static inline bool inputSide(unsigned i) { return i == Microphone || i == SpeakerTap; }
static inline bool hiddenSide(unsigned i) { return (i & 1u) != 0; }
static inline unsigned channels(unsigned i) { return i < Speaker ? 1 : 2; }
static inline unsigned sampleRate(unsigned i) { return i < Speaker ? 16000 : 48000; }

static inline AudioStreamBasicDescription nativeFormat(unsigned i) {
    const unsigned bytes = channels(i) * sizeof(Float32);
    return (AudioStreamBasicDescription){
        .mSampleRate = sampleRate(i), .mFormatID = kAudioFormatLinearPCM,
        .mFormatFlags = kAudioFormatFlagsNativeFloatPacked,
        .mBytesPerPacket = bytes, .mFramesPerPacket = 1, .mBytesPerFrame = bytes,
        .mChannelsPerFrame = channels(i), .mBitsPerChannel = 32
    };
}

enum { Capacity = 8192, IndexMask = Capacity - 1 };
_Static_assert(ATOMIC_LLONG_LOCK_FREE == 2 && ATOMIC_BOOL_LOCK_FREE == 2 &&
               ATOMIC_INT_LOCK_FREE == 2, "audio callbacks require lock-free atomics");

typedef struct {
    unsigned epoch;
    Float32 samples[2];
} Frame;

// The two sides can start and stop independently. A new epoch makes
// samples from a previous connection ineligible for playback. Only the
// consumer advances readHead and only the producer advances writeHead.
// A second simultaneous callback on the same side gets silence or drops
// its block instead of waiting for the first.
typedef struct {
    atomic_ullong readHead;
    atomic_ullong writeHead;
    atomic_bool reading;
    atomic_bool writing;
    atomic_uint epoch;
    Frame frames[Capacity];
} AudioRing;

static inline unsigned queueSize(AudioRing *q) {
    unsigned long long r = atomic_load_explicit(&q->readHead, memory_order_acquire);
    unsigned long long w = atomic_load_explicit(&q->writeHead, memory_order_acquire);
    return w - r > Capacity ? Capacity : (unsigned)(w - r);
}

static inline unsigned enqueue(AudioRing *q, unsigned epoch, const Float32 *src,
                               unsigned count, unsigned ch) {
    if (atomic_exchange_explicit(&q->writing, true, memory_order_acquire)) return 0;
    unsigned long long w = atomic_load_explicit(&q->writeHead, memory_order_relaxed);
    unsigned long long r = atomic_load_explicit(&q->readHead, memory_order_acquire);
    unsigned space = Capacity - (unsigned)(w - r);
    if (count > space) count = space;
    for (unsigned j = 0; j < count; ++j) {
        Frame *dst = &q->frames[(w+j) & IndexMask];
        dst->epoch = epoch;
        dst->samples[0] = src[ch*j];
        if (ch == 2) dst->samples[1] = src[ch*j+1];
    }
    atomic_store_explicit(&q->writeHead, w + count, memory_order_release);
    atomic_store_explicit(&q->writing, false, memory_order_release);
    return count;
}

static inline unsigned dequeue(AudioRing *q, unsigned epoch, Float32 *dst,
                               unsigned count, unsigned ch) {
    memset(dst, 0, (size_t)count * ch * sizeof(*dst));
    if (atomic_exchange_explicit(&q->reading, true, memory_order_acquire)) return 0;
    unsigned long long r = atomic_load_explicit(&q->readHead, memory_order_relaxed);
    unsigned long long w = atomic_load_explicit(&q->writeHead, memory_order_acquire);
    unsigned n = 0;
    while (r != w && n < count) {
        const Frame *src = &q->frames[r++ & IndexMask];
        if (src->epoch != epoch) continue;
        dst[ch*n] = src->samples[0];
        if (ch == 2) dst[ch*n+1] = src->samples[1];
        ++n;
    }
    atomic_store_explicit(&q->readHead, r, memory_order_release);
    atomic_store_explicit(&q->reading, false, memory_order_release);
    return n;
}
#endif
