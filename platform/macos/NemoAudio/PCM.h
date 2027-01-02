// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

#ifndef NEMO_PCM_H
#define NEMO_PCM_H
#include "Routes.h"
#include <CoreAudio/CoreAudio.h>

typedef struct {
    AudioRing ring;
    unsigned index;
    atomic_bool failed;
    atomic_uint heartbeat;
} PipeState;

static Float32 toFloat(int16_t sample) { return sample / 32768.0f; }

static int16_t toPCM(Float32 sample) {
    if (sample != sample) return 0;
    if (sample >= 1.0f) return INT16_MAX;
    if (sample <= -1.0f) return INT16_MIN;
    return (int16_t)(sample * 32768.0f);
}

// A single interleaved Float32 stream, validated again on every callback.
// All file I/O and PCM conversion happen on the helper's main thread.
static OSStatus audioIO(AudioObjectID deviceID, const AudioTimeStamp *now,
                        const AudioBufferList *inputs, const AudioTimeStamp *inTime,
                        AudioBufferList *outputs, const AudioTimeStamp *outTime, void *ctx) {
    PipeState *state = ctx;
    unsigned ch = channels(state->index);
    bool input = inputSide(state->index);
    const AudioBufferList *list = input ? inputs : outputs;
    if (!list || list->mNumberBuffers != 1 || list->mBuffers[0].mNumberChannels != ch ||
        list->mBuffers[0].mDataByteSize % (sizeof(Float32)*ch) != 0) {
        atomic_store(&state->failed, true);
        return noErr;
    }
    const AudioBuffer *buf = list->mBuffers;
    atomic_fetch_add_explicit(&state->heartbeat, 1, memory_order_relaxed);
    if (!buf->mData) return noErr;
    unsigned n = buf->mDataByteSize / (sizeof(Float32)*ch);
    if (input) enqueue(&state->ring, 0, buf->mData, n, ch);
    else dequeue(&state->ring, 0, buf->mData, n, ch);
    return noErr;
}
#endif
