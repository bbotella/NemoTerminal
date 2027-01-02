// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Load the signed bundle as a CFPlugIn in this process only. No HAL
// installation, permission requests or access to audio hardware.
// covers: MEDIA-HAL-001
#include <CoreAudio/AudioServerPlugIn.h>
#include <CoreFoundation/CFPlugInCOM.h>
#include <mach/mach_time.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
#include "PCM.h"

#define CHECK(x) do { if (!(x)) { fprintf(stderr, "%s:%d: %s\n", __FILE__, __LINE__, #x); exit(1); } } while (0)
#define OK(x) CHECK((x) == noErr)
#define HAL (*driver)

typedef AudioObjectID ID;
typedef AudioObjectPropertyAddress Address;
static AudioServerPlugInDriverRef driver;
static ID devices[DeviceCount], streams[DeviceCount];
static AudioServerPlugInIOCycleInfo cycle;
static int notices;

static OSStatus changed(AudioServerPlugInHostRef h, ID obj, UInt32 n, const Address *a) {
    CHECK(n == 1 && a->mSelector == kAudioStreamPropertyIsActive);
    notices++;
    return noErr;
}
static const AudioServerPlugInHostInterface host = {.PropertiesChanged = changed};
static Address global(UInt32 s) { return (Address){s, kAudioObjectPropertyScopeGlobal, 0}; }

static void readValue(ID id, Address a, UInt32 bytes, void *target) {
    CHECK(HAL->HasProperty(driver, id, 0, &a));
    UInt32 size = 0, used = 0;
    OK(HAL->GetPropertyDataSize(driver, id, 0, &a, 0, NULL, &size));
    CHECK(size == bytes);
    OK(HAL->GetPropertyData(driver, id, 0, &a, 0, NULL, bytes, &used, target));
    CHECK(used == bytes);
}
static UInt32 number(ID id, UInt32 s) {
    UInt32 value;
    readValue(id, global(s), sizeof(value), &value);
    return value;
}
static void checkDevice(unsigned i) {
    ID id = devices[i];
    CHECK(number(id, kAudioObjectPropertyOwner) == kAudioObjectPlugInObject);
    CHECK(number(id, kAudioObjectPropertyClass) == kAudioDeviceClassID);
    CHECK(number(id, kAudioDevicePropertyIsHidden) == hiddenSide(i));
    CHECK(number(id, kAudioDevicePropertyDeviceIsRunning) == 0);
    CHECK(number(id, kAudioDevicePropertyZeroTimeStampPeriod) >= 10923);
    CHECK(number(id, kAudioDevicePropertyTransportType) == kAudioDeviceTransportTypeVirtual);
    CFStringRef uid;
    readValue(id, global(kAudioDevicePropertyDeviceUID), sizeof(uid), &uid);
    CHECK(CFEqual(uid, uidFor(i)));
    UInt32 used;
    ID back;
    Address translate = global(kAudioPlugInPropertyTranslateUIDToDevice);
    OK(HAL->GetPropertyData(driver, kAudioObjectPlugInObject, 0, &translate,
                            sizeof(uid), &uid, sizeof(back), &used, &back));
    CHECK(used == sizeof(back) && id == back);
    CFRelease(uid);
    ID sid;
    Address a = global(kAudioDevicePropertyStreams);
    a.mScope = inputSide(i) ? kAudioObjectPropertyScopeInput : kAudioObjectPropertyScopeOutput;
    readValue(id, a, sizeof(sid), &sid);
    streams[i] = sid;
    a.mScope = inputSide(i) ? kAudioObjectPropertyScopeOutput : kAudioObjectPropertyScopeInput;
    readValue(id, a, 0, &back);
    CHECK(number(sid, kAudioObjectPropertyOwner) == id);
    CHECK(number(sid, kAudioStreamPropertyDirection) == inputSide(i));
    Float64 rate;
    readValue(id, global(kAudioDevicePropertyNominalSampleRate), sizeof(rate), &rate);
    CHECK(rate == (i < Speaker ? 16000 : 48000));
    AudioStreamBasicDescription fmt;
    a = global(kAudioStreamPropertyPhysicalFormat);
    readValue(sid, a, sizeof(fmt), &fmt);
    CHECK(fmt.mSampleRate == rate && fmt.mChannelsPerFrame == (i < Speaker ? 1 : 2));
    CHECK(fmt.mFormatID == kAudioFormatLinearPCM && fmt.mBitsPerChannel == 32);
    CHECK(fmt.mBytesPerFrame == fmt.mChannelsPerFrame * 4 &&
          fmt.mFormatFlags == kAudioFormatFlagsNativeFloatPacked);
    CHECK(HAL->GetPropertyData(driver, sid, 0, &a, 0, NULL, 1, &used, &fmt) == kAudioHardwareBadPropertySizeError);
    CHECK(used == 0);
    OK(HAL->SetPropertyData(driver, sid, 0, &a, 0, NULL, sizeof(fmt), &fmt));
    fmt.mSampleRate = 44100;
    CHECK(HAL->SetPropertyData(driver, sid, 0, &a, 0, NULL, sizeof(fmt), &fmt) == kAudioDeviceUnsupportedFormatError);
    Boolean yes, inPlace;
    OK(HAL->WillDoIOOperation(driver, id, 0, kAudioServerPlugInIOOperationReadInput, &yes, &inPlace));
    CHECK(yes == inputSide(i) && inPlace);
    OK(HAL->WillDoIOOperation(driver, id, 0, kAudioServerPlugInIOOperationWriteMix, &yes, &inPlace));
    CHECK(yes != inputSide(i) && inPlace);
}

static void io(unsigned i, unsigned n, Float32 *buf) {
    ID id = devices[i];
    UInt32 op = inputSide(i) ? kAudioServerPlugInIOOperationReadInput : kAudioServerPlugInIOOperationWriteMix;
    OK(HAL->BeginIOOperation(driver, id, 1, op, n, &cycle));
    OK(HAL->DoIOOperation(driver, id, streams[i], 1, op, n, &cycle, buf, NULL));
    OK(HAL->EndIOOperation(driver, id, 1, op, n, &cycle));
}

static void route(unsigned out, unsigned in) {
    const unsigned ch = channels(in);
    static Float32 src[2*(Capacity+4)], dst[2*(Capacity+4)];
    for (unsigned j = 0; j < ch*(Capacity+4); ++j) src[j] = (j%2 ? -1 : 1) * (1+j/32768.f)/2;
    OK(HAL->StartIO(driver, devices[in], 1));
    io(in, 8, dst);
    for (unsigned j = 0; j < 8*ch; ++j) CHECK(dst[j] == 0);
    OK(HAL->StartIO(driver, devices[out], 1));
    CHECK(number(devices[in], kAudioDevicePropertyDeviceIsRunning));
    CHECK(HAL->StartIO(driver, devices[hiddenSide(in) ? in : out], 2) != noErr);
    unsigned visible = hiddenSide(in) ? out : in;
    OK(HAL->StartIO(driver, devices[visible], 2));
    OK(HAL->StopIO(driver, devices[visible], 2));
    io(out, 37, src);
    io(in, 9, dst);
    io(in, 29, dst+9*ch);
    CHECK(!memcmp(src, dst, 37*ch*sizeof(Float32)));
    CHECK(dst[37*ch] == 0);
    io(out, Capacity+4, src);
    io(in, Capacity+4, dst);
    CHECK(!memcmp(src, dst, Capacity*ch*sizeof(Float32)));
    for (unsigned j = Capacity*ch; j < (Capacity+4)*ch; ++j) CHECK(dst[j] == 0);
    io(out, 3, src);
    OK(HAL->StopIO(driver, devices[in], 1));
    OK(HAL->StartIO(driver, devices[in], 1));
    io(in, 3, dst);
    for (unsigned j = 0; j < 3*ch; ++j) CHECK(dst[j] == 0);
    Address a = global(kAudioStreamPropertyIsActive);
    for (UInt32 enabled = 0; enabled <= 1; ++enabled) {
        OK(HAL->SetPropertyData(driver, streams[in], 0, &a, 0, NULL, sizeof(enabled), &enabled));
        io(out, 8, src);
        io(in, 8, dst);
        for (unsigned j = 0; j < ch*8; ++j) CHECK(dst[j] == (enabled ? src[j] : 0));
    }
    OK(HAL->StopIO(driver, devices[out], 1));
    OK(HAL->StopIO(driver, devices[in], 1));
    CHECK(HAL->StopIO(driver, devices[in], 1) != noErr);
    CHECK(!number(devices[in], kAudioDevicePropertyDeviceIsRunning));
}

static AudioRing shared;
enum { StressFrames = 1000000 };
static void *producer(void *unused) {
    for (unsigned j = 1; j <= StressFrames;) {
        Float32 s[2] = {(Float32)j, -(Float32)j};
        j += enqueue(&shared, 0, s, 1, 2);
    }
    return NULL;
}
static void stress(void) {
    pthread_t thread;
    CHECK(!pthread_create(&thread, NULL, producer, NULL));
    for (unsigned j = 1; j <= StressFrames;) {
        Float32 b[64];
        unsigned n = dequeue(&shared, 0, b, 32, 2);
        for (unsigned k = 0; k < n; ++k, ++j)
            CHECK(b[2*k] == (Float32)j && b[2*k+1] == -(Float32)j);
    }
    CHECK(!pthread_join(thread, NULL));
    CHECK(queueSize(&shared) == 0);
}

static void adapter(void) {
    for (int j = INT16_MIN; j <= INT16_MAX; ++j) CHECK(toPCM(toFloat((int16_t)j)) == j);
    CHECK(toPCM(-2) == INT16_MIN && toPCM(2) == INT16_MAX);
    static PipeState feed = {.index = MicrophoneFeed}, tap = {.index = SpeakerTap};
    AudioTimeStamp ts = {0};
    Float32 src[] = {-1.0f, 0.125f, -0.75f, 0.25f, 0.5f, 0.1f};
    Float32 dst[6] = {0};
    AudioBufferList mono = {1, {{1, sizeof(dst), dst}}};
    AudioBufferList stereo = {1, {{2, sizeof(src), src}}};
    CHECK(enqueue(&feed.ring, 0, src, 6, 1) == 6);
    OK(audioIO(0, &ts, &stereo, &ts, &mono, &ts, &feed));
    CHECK(!memcmp(src, dst, sizeof(src)));
    OK(audioIO(0, &ts, &stereo, &ts, &mono, &ts, &feed));
    for (unsigned j = 0; j < 6; j++) CHECK(dst[j] == 0);
    OK(audioIO(0, &ts, &stereo, &ts, &mono, &ts, &tap));
    CHECK(dequeue(&tap.ring, 0, dst, 3, 2) == 3 && !memcmp(src, dst, sizeof(src)));
    CHECK(!atomic_load(&tap.failed));
    OK(audioIO(0, &ts, &mono, &ts, &stereo, &ts, &tap));
    CHECK(atomic_load(&tap.failed));
    puts("PASS  All 65,536 s16le values, clipping, channel order and incomplete buffers");
}

int main(int argc, char **argv) {
    CHECK(argc == 2);
    CFURLRef url = CFURLCreateFromFileSystemRepresentation(NULL, (const UInt8 *)argv[1], strlen(argv[1]), true);
    CFPlugInRef plugin = CFPlugInCreate(NULL, url);
    CFRelease(url);
    CHECK(plugin);
    CFArrayRef factories = CFPlugInFindFactoriesForPlugInTypeInPlugIn(kAudioServerPlugInTypeUUID, plugin);
    CHECK(factories && CFArrayGetCount(factories) == 1);
    void *p = CFPlugInInstanceCreate(NULL, CFArrayGetValueAtIndex(factories, 0), kAudioServerPlugInTypeUUID);
    CHECK(p);
    IUnknownVTbl **unknown = p;
    CHECK((*unknown)->QueryInterface(p, CFUUIDGetUUIDBytes(kAudioServerPlugInDriverInterfaceUUID), (void **)&driver) == S_OK);
    CHECK((*unknown)->Release(p) == 1);
    OK(HAL->Initialize(driver, &host));
    readValue(kAudioObjectPlugInObject, global(kAudioPlugInPropertyDeviceList), sizeof(devices), devices);
    for (unsigned j = 0; j < DeviceCount; ++j) checkDevice(j);
    route(MicrophoneFeed, Microphone);
    route(Speaker, SpeakerTap);
    CHECK(notices == 4);
    Float64 s0, s1;
    UInt64 t0, t1, seed0, seed1;
    ID id = devices[Speaker];
    OK(HAL->StartIO(driver, id, 1));
    OK(HAL->GetZeroTimeStamp(driver, id, 1, &s0, &t0, &seed0));
    usleep(300000);
    OK(HAL->GetZeroTimeStamp(driver, id, 1, &s1, &t1, &seed1));
    CHECK(t1 <= mach_absolute_time() && t1 > t0 && s1 > s0 && seed0 && seed0 == seed1);
    mach_timebase_info_data_t tb;
    CHECK(mach_timebase_info(&tb) == KERN_SUCCESS);
    double rate = (s1 - s0) * 1e9 * tb.denom / (t1 - t0) / tb.numer;
    CHECK(rate > 47999.9 && rate < 48000.1);
    OK(HAL->StopIO(driver, id, 1));
    CHECK(HAL->Release(driver) == 0);
    CFRelease(factories);
    CFRelease(plugin);
    adapter();
    stress();
    puts("PASS  Core Audio factory, 4 devices, stream formats, clock, mono and stereo routing, underrun, overrun, detach, 1,000,000 concurrent frames");
    return 0;
}
