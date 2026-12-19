// icastd - on-device server for iCast (mirroring and control of a jailbroken iPhone or iPad).
//
// One standalone process, pushed to a temp path and run
// over a shell. It captures the composited display, hardware-encodes H.264 and streams
// it on one socket; it reads input events on another socket and injects them as HID
// events. It never injects into SpringBoard/backboardd, installs nothing, and exits
// when the host goes away.
//
// Wire protocol (all integers big-endian), TCP on 127.0.0.1:<port>:
//   host -> device, first bytes of every connection:  'V' or 'C', then the 16-byte
//       session token (given to the server on its stdin at start)
//   video ('V') device -> host:
//       "ISCP" u32 width u32 height                      (stream header)
//       repeated: u64 pts_us, u32 flags, u32 len, payload (Annex-B)
//                 flags: 1 = config (SPS+PPS), 2 = key frame
//   control ('C') host -> device:
//       1 touch   : u8 action(0 down,1 up,2 move) u8 finger u16 x u16 y   (0..65535, panel space)
//       2 key     : u16 usagePage u16 usage u8 down
//       3 setclip : u32 len, utf8
//       4 getclip
//       5 keyframe request
//       6 release-all
//   control device -> host:
//       1 clipboard : u32 len, utf8

#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <VideoToolbox/VideoToolbox.h>
#import <ImageIO/ImageIO.h>
#import <IOSurface/IOSurfaceRef.h>
#import <mach/mach_time.h>
#import <sys/socket.h>
#import <netinet/in.h>
#import <netinet/tcp.h>
#import <arpa/inet.h>
#import <dlfcn.h>
#import <signal.h>
#import <unistd.h>
#import <pthread.h>
#import <objc/runtime.h>
#import <objc/message.h>

#define LOG(fmt, ...) fprintf(stderr, "[icastd] " fmt "\n", ##__VA_ARGS__)

// ---------------------------------------------------------------------------------
// Private API declarations (IOKit HID, QuartzCore render server)
// ---------------------------------------------------------------------------------
typedef struct __IOHIDEvent *IOHIDEventRef;
typedef struct __IOHIDEventSystemClient *IOHIDEventSystemClientRef;
typedef double IOHIDFloat;

extern IOHIDEventRef IOHIDEventCreateDigitizerEvent(CFAllocatorRef, uint64_t ts, uint32_t type,
    uint32_t index, uint32_t identity, uint32_t eventMask, uint32_t buttonMask, IOHIDFloat x,
    IOHIDFloat y, IOHIDFloat z, IOHIDFloat tipPressure, IOHIDFloat barrelPressure, Boolean range,
    Boolean touch, uint32_t options);
extern IOHIDEventRef IOHIDEventCreateDigitizerFingerEvent(CFAllocatorRef, uint64_t ts,
    uint32_t index, uint32_t identity, uint32_t eventMask, IOHIDFloat x, IOHIDFloat y, IOHIDFloat z,
    IOHIDFloat tipPressure, IOHIDFloat twist, Boolean range, Boolean touch, uint32_t options);
extern IOHIDEventRef IOHIDEventCreateKeyboardEvent(CFAllocatorRef, uint64_t ts, uint32_t usagePage,
    uint32_t usage, Boolean down, uint32_t options);
extern void IOHIDEventAppendEvent(IOHIDEventRef parent, IOHIDEventRef child, uint32_t options);
extern void IOHIDEventSetIntegerValue(IOHIDEventRef, uint32_t field, long value);
extern void IOHIDEventSetFloatValue(IOHIDEventRef, uint32_t field, IOHIDFloat value);
extern void IOHIDEventSetSenderID(IOHIDEventRef, uint64_t senderID);
extern uint64_t IOHIDEventGetSenderID(IOHIDEventRef);
extern uint32_t IOHIDEventGetType(IOHIDEventRef);
extern IOHIDEventSystemClientRef IOHIDEventSystemClientCreate(CFAllocatorRef);
extern void IOHIDEventSystemClientDispatchEvent(IOHIDEventSystemClientRef, IOHIDEventRef);
extern void IOHIDEventSystemClientScheduleWithRunLoop(IOHIDEventSystemClientRef, CFRunLoopRef, CFStringRef);
extern void IOHIDEventSystemClientRegisterEventCallback(IOHIDEventSystemClientRef, void *cb, void *target, void *refcon);

enum {
    kDigRange = 1 << 0, kDigTouch = 1 << 1, kDigPosition = 1 << 2, kDigIdentity = 1 << 5,
    kTransducerHand = 3,
    kEventTypeDigitizer = 11,
    kFieldIsBuiltIn = 4,
    kFieldDigEventMask = 0xb0007, kFieldDigRange = 0xb0008, kFieldDigTouch = 0xb0009,
    kFieldDigMajorRadius = 0xb0014, kFieldDigMinorRadius = 0xb0015,
    kFieldDigIsDisplayIntegrated = 0xb0019,
};

typedef void (*RenderDisplayFn)(uint32_t client, CFStringRef display, IOSurfaceRef surface, int x, int y);

// ---------------------------------------------------------------------------------
// Globals
// ---------------------------------------------------------------------------------
static int gPort = 27183;
static int gMaxSize = 0;           // longest side of the encoded video; 0 = native
static int gFps = 60;
static int gBitrate = 8000000;
static uint8_t gToken[16];
static BOOL gStdinWatch = YES;
static BOOL gClipboard = NO;
static BOOL gWake = YES;
static uint64_t gSenderOverride = 0;

static int gNativeW = 0, gNativeH = 0;
static int gVideoW = 0, gVideoH = 0;

static int gVideoFd = -1;
static int gControlFd = -1;
static pthread_mutex_t gVideoLock = PTHREAD_MUTEX_INITIALIZER;
static pthread_mutex_t gControlWriteLock = PTHREAD_MUTEX_INITIALIZER;
static volatile BOOL gNeedConfig = YES;
static volatile BOOL gForceKey = YES;
static volatile BOOL gEverConnected = NO;

static mach_timebase_info_data_t gTimebase;
static uint64_t nowUs(void) {
    return mach_absolute_time() * gTimebase.numer / gTimebase.denom / 1000ull;
}

// ---------------------------------------------------------------------------------
// Socket helpers
// ---------------------------------------------------------------------------------
static BOOL sendAll(int fd, const void *buf, size_t len) {
    const uint8_t *p = buf;
    while (len) {
        ssize_t n = send(fd, p, len, 0);
        if (n <= 0) { if (n < 0 && errno == EINTR) continue; return NO; }
        p += n; len -= (size_t)n;
    }
    return YES;
}
static BOOL recvAll(int fd, void *buf, size_t len) {
    uint8_t *p = buf;
    while (len) {
        ssize_t n = recv(fd, p, len, 0);
        if (n <= 0) { if (n < 0 && errno == EINTR) continue; return NO; }
        p += n; len -= (size_t)n;
    }
    return YES;
}
static void put32(uint8_t *b, uint32_t v) { b[0] = v >> 24; b[1] = v >> 16; b[2] = v >> 8; b[3] = v; }
static void put64(uint8_t *b, uint64_t v) { put32(b, (uint32_t)(v >> 32)); put32(b + 4, (uint32_t)v); }
static uint16_t get16(const uint8_t *b) { return (uint16_t)((b[0] << 8) | b[1]); }
static uint32_t get32(const uint8_t *b) { return ((uint32_t)b[0] << 24) | (b[1] << 16) | (b[2] << 8) | b[3]; }

// ---------------------------------------------------------------------------------
// Screen capture
// ---------------------------------------------------------------------------------
static RenderDisplayFn renderFn(void) {
    static RenderDisplayFn fn; static dispatch_once_t once;
    dispatch_once(&once, ^{
        dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", RTLD_NOW);
        fn = (RenderDisplayFn)dlsym(RTLD_DEFAULT, "CARenderServerRenderDisplay");
    });
    return fn;
}

static BOOL detectScreenSize(void) {
    if (gNativeW > 0 && gNativeH > 0) return YES;
    void *mg = dlopen("/usr/lib/libMobileGestalt.dylib", RTLD_NOW);
    CFTypeRef (*copyAnswer)(CFStringRef) = mg ? dlsym(mg, "MGCopyAnswer") : NULL;
    if (copyAnswer) {
        CFTypeRef w = copyAnswer(CFSTR("main-screen-width"));
        CFTypeRef h = copyAnswer(CFSTR("main-screen-height"));
        if (w && h && CFGetTypeID(w) == CFNumberGetTypeID() && CFGetTypeID(h) == CFNumberGetTypeID()) {
            CFNumberGetValue(w, kCFNumberIntType, &gNativeW);
            CFNumberGetValue(h, kCFNumberIntType, &gNativeH);
        }
        if (w) CFRelease(w);
        if (h) CFRelease(h);
    }
    return gNativeW > 0 && gNativeH > 0;
}

static IOSurfaceRef createSurface(int w, int h) {
    int bpr = (int)IOSurfaceAlignProperty(kIOSurfaceBytesPerRow, 4 * (size_t)w);
    NSDictionary *props = @{
        (id)kIOSurfaceBytesPerElement: @4,
        (id)kIOSurfaceBytesPerRow: @(bpr),
        (id)kIOSurfaceWidth: @(w),
        (id)kIOSurfaceHeight: @(h),
        (id)kIOSurfacePixelFormat: @((uint32_t)'BGRA'),
        (id)kIOSurfaceAllocSize: @((size_t)bpr * (size_t)h),
    };
    return IOSurfaceCreate((__bridge CFDictionaryRef)props);
}

#define POOL 3
static IOSurfaceRef gPool[POOL];
static IOSurfaceRef gSurface;   // surface the next capture renders into
static int gPoolIdx;

static BOOL captureInit(void) {
    if (!renderFn()) { LOG("CARenderServerRenderDisplay not found"); return NO; }
    if (!detectScreenSize()) { LOG("cannot determine screen size (pass --size WxH)"); return NO; }
    if (gNativeW < 64 || gNativeH < 64 || gNativeW > 8192 || gNativeH > 8192) {
        LOG("implausible screen size %dx%d", gNativeW, gNativeH); return NO;
    }
    for (int i = 0; i < POOL; i++) {
        gPool[i] = createSurface(gNativeW, gNativeH);
        if (!gPool[i]) { LOG("IOSurfaceCreate failed"); return NO; }
    }
    gSurface = gPool[0];
    return YES;
}

static void captureFrame(void) {
    renderFn()(0, CFSTR("LCD"), gSurface, 0, 0);
}

// ---------------------------------------------------------------------------------
// H.264 encoder (VideoToolbox, hardware)
// ---------------------------------------------------------------------------------
static VTCompressionSessionRef gSession;
static NSData *gLastConfig;

static void setInt(CFStringRef key, int v) {
    CFNumberRef n = CFNumberCreate(NULL, kCFNumberIntType, &v);
    VTSessionSetProperty(gSession, key, n);
    CFRelease(n);
}

static void appendStartCode(NSMutableData *d) {
    static const uint8_t sc[4] = {0, 0, 0, 1};
    [d appendBytes:sc length:4];
}

// Receives each encoded packet. Config is sent when it changes or a client just joined.
typedef void (^PacketSink)(uint64_t ptsUs, uint32_t flags, NSData *payload);
static PacketSink gSink;

static void handleSample(CMSampleBufferRef sample, uint64_t ptsUs) {
    BOOL key = YES;
    CFArrayRef att = CMSampleBufferGetSampleAttachmentsArray(sample, false);
    if (att && CFArrayGetCount(att) > 0) {
        CFDictionaryRef d = CFArrayGetValueAtIndex(att, 0);
        CFBooleanRef notSync = NULL;
        if (CFDictionaryGetValueIfPresent(d, kCMSampleAttachmentKey_NotSync, (const void **)&notSync) &&
            notSync && CFBooleanGetValue(notSync)) key = NO;
    }
    if (key) {
        CMFormatDescriptionRef fmt = CMSampleBufferGetFormatDescription(sample);
        size_t count = 0;
        NSMutableData *cfg = [NSMutableData data];
        if (fmt && CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, 0, NULL, NULL, &count, NULL) == noErr) {
            for (size_t i = 0; i < count; i++) {
                const uint8_t *ps = NULL; size_t len = 0;
                if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, i, &ps, &len, NULL, NULL) == noErr && ps) {
                    appendStartCode(cfg);
                    [cfg appendBytes:ps length:len];
                }
            }
        }
        if (cfg.length == 0) return; // undecodable without parameter sets; wait for the next key frame
        if (gNeedConfig || ![cfg isEqualToData:gLastConfig]) {
            gLastConfig = cfg;
            gNeedConfig = NO;
            gSink(0, 1, cfg);
        }
    } else if (gNeedConfig) {
        return; // a new client cannot start on a delta frame
    }

    CMBlockBufferRef bb = CMSampleBufferGetDataBuffer(sample);
    if (!bb) return;
    size_t total = CMBlockBufferGetDataLength(bb);
    NSMutableData *avcc = [NSMutableData dataWithLength:total];
    if (CMBlockBufferCopyDataBytes(bb, 0, total, avcc.mutableBytes) != noErr) return;

    // AVCC (4-byte length prefixes) -> Annex-B (start codes), in place.
    uint8_t *p = avcc.mutableBytes;
    size_t off = 0;
    while (off + 4 <= total) {
        uint32_t n = get32(p + off);
        if (n > total - off - 4) return; // malformed
        p[off] = 0; p[off + 1] = 0; p[off + 2] = 0; p[off + 3] = 1;
        off += 4 + n;
    }
    gSink(ptsUs, key ? 2 : 0, avcc);
}

static BOOL encoderInit(void) {
    NSDictionary *srcAttrs = @{
        (id)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_32BGRA),
        (id)kCVPixelBufferIOSurfacePropertiesKey: @{},
    };
    OSStatus s = VTCompressionSessionCreate(kCFAllocatorDefault, gVideoW, gVideoH, kCMVideoCodecType_H264,
                                            NULL, (__bridge CFDictionaryRef)srcAttrs, NULL, NULL, NULL, &gSession);
    if (s != noErr || !gSession) { LOG("VTCompressionSessionCreate failed: %d", (int)s); gSession = NULL; return NO; }
    VTSessionSetProperty(gSession, kVTCompressionPropertyKey_RealTime, kCFBooleanTrue);
    VTSessionSetProperty(gSession, kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse);
    VTSessionSetProperty(gSession, kVTCompressionPropertyKey_ProfileLevel, kVTProfileLevel_H264_High_AutoLevel);
    setInt(kVTCompressionPropertyKey_MaxKeyFrameInterval, gFps * 10);
    setInt(kVTCompressionPropertyKey_ExpectedFrameRate, gFps);
    setInt(kVTCompressionPropertyKey_AverageBitRate, gBitrate);
    s = VTCompressionSessionPrepareToEncodeFrames(gSession);
    if (s != noErr) { LOG("PrepareToEncodeFrames failed: %d", (int)s); return NO; }
    return YES;
}

// Capture + encode one frame synchronously. Returns NO on a hard encoder error.
static uint64_t gCapUs, gEncUs;
static volatile int32_t gInFlight, gEncodeErrors;
// sync: wait for the encoder before returning (probes). Otherwise frames are pipelined:
// the next capture goes to another surface while the encoder is still reading this one.
static BOOL encodeOneFrame(BOOL sync) {
    @autoreleasepool {
        if (!sync) {
            if (gInFlight >= POOL - 1) return YES; // encoder is behind: drop this tick
            gPoolIdx = (gPoolIdx + 1) % POOL;
            gSurface = gPool[gPoolIdx];
        }
        uint64_t c0 = nowUs();
        captureFrame();
        gCapUs += nowUs() - c0;
        CVPixelBufferRef pb = NULL;
        if (CVPixelBufferCreateWithIOSurface(kCFAllocatorDefault, gSurface, NULL, &pb) != kCVReturnSuccess || !pb) {
            LOG("CVPixelBufferCreateWithIOSurface failed"); return NO;
        }
        uint64_t pts = nowUs();
        uint64_t e0 = pts;
        NSDictionary *opts = nil;
        if (gForceKey) { gForceKey = NO; opts = @{(id)kVTEncodeFrameOptionKey_ForceKeyFrame: @YES}; }
        __block BOOL hardError = NO;
        __sync_fetch_and_add(&gInFlight, 1);
        OSStatus es = VTCompressionSessionEncodeFrameWithOutputHandler(
            gSession, pb, CMTimeMake((int64_t)pts, 1000000), kCMTimeInvalid, (__bridge CFDictionaryRef)opts, NULL,
            ^(OSStatus status, VTEncodeInfoFlags flags, CMSampleBufferRef sample) {
                __sync_fetch_and_sub(&gInFlight, 1);
                if (status != noErr) { hardError = YES; __sync_fetch_and_add(&gEncodeErrors, 1); LOG("encode callback status %d", (int)status); return; }
                if (!sample || (flags & kVTEncodeInfo_FrameDropped)) return;
                handleSample(sample, pts);
            });
        if (es != noErr) __sync_fetch_and_sub(&gInFlight, 1);
        if (es == noErr && sync) VTCompressionSessionCompleteFrames(gSession, kCMTimeInvalid);
        gEncUs += nowUs() - e0;
        CVPixelBufferRelease(pb);
        if (es != noErr) { LOG("EncodeFrame failed: %d", (int)es); return NO; }
        return !hardError;
    }
}

static void computeVideoSize(void) {
    double w = gNativeW, h = gNativeH;
    if (gMaxSize > 0) {
        double longest = MAX(w, h);
        if (longest > gMaxSize) { double f = gMaxSize / longest; w *= f; h *= f; }
    }
    gVideoW = ((int)(w + 0.5)) & ~1;
    gVideoH = ((int)(h + 0.5)) & ~1;
    if (gVideoW < 16) gVideoW = 16;
    if (gVideoH < 16) gVideoH = 16;
}

// ---------------------------------------------------------------------------------
// HID injection
// ---------------------------------------------------------------------------------
#define MAX_FINGERS 10
typedef struct { BOOL down; BOOL edge; double x, y; } Finger;
static uint32_t gEdgeMask = 1 << 11; // kIOHIDDigitizerEventFromEdgeTip: lets UIKit recognise edge swipes (Back)
static double gEdgeZone = 0.03;
static Finger gFingers[MAX_FINGERS];
static IOHIDEventSystemClientRef gHidClient, gHidMonitor;
static uint64_t gSenderID = 0x8000000817319371ull; // replaced once a real touch is observed
static dispatch_queue_t gHidQueue;
static NSMutableSet<NSNumber *> *gKeysDown;

static void senderCallback(void *target, void *refcon, void *service, IOHIDEventRef event) {
    static BOOL learned = NO;
    if (!learned && !gSenderOverride && IOHIDEventGetType(event) == kEventTypeDigitizer) {
        uint64_t sid = IOHIDEventGetSenderID(event);
        if (sid) { learned = YES; gSenderID = sid; LOG("learned digitizer sender id 0x%llx", sid); }
    }
}

static BOOL hidInit(void) {
    gHidQueue = dispatch_queue_create("icast.hid", DISPATCH_QUEUE_SERIAL);
    gKeysDown = [NSMutableSet set];
    gHidClient = IOHIDEventSystemClientCreate(kCFAllocatorDefault);
    if (!gHidClient) { LOG("IOHIDEventSystemClientCreate returned NULL"); return NO; }
    if (gSenderOverride) gSenderID = gSenderOverride;
    gHidMonitor = IOHIDEventSystemClientCreate(kCFAllocatorDefault);
    if (gHidMonitor) {
        IOHIDEventSystemClientRegisterEventCallback(gHidMonitor, (void *)senderCallback, NULL, NULL);
        IOHIDEventSystemClientScheduleWithRunLoop(gHidMonitor, CFRunLoopGetMain(), kCFRunLoopDefaultMode);
    }
    return YES;
}

// Dispatch one hand event describing every active finger, plus `changed` (the finger whose
// state just changed; it is included even when it has just lifted).
static void dispatchTouches(int changed, int action) {
    if (!gHidClient) return;
    uint64_t ts = mach_absolute_time();
    BOOL anyDown = NO;
    for (int i = 0; i < MAX_FINGERS; i++) if (gFingers[i].down) anyDown = YES;

    uint32_t parentMask = (action == 2) ? kDigPosition : (kDigRange | kDigTouch | kDigIdentity);
    IOHIDEventRef parent = IOHIDEventCreateDigitizerEvent(kCFAllocatorDefault, ts, kTransducerHand, 0, 0,
                                                          parentMask, 0, 0, 0, 0, 0, 0, anyDown, anyDown, 0);
    IOHIDEventSetIntegerValue(parent, kFieldIsBuiltIn, 1);
    IOHIDEventSetIntegerValue(parent, kFieldDigIsDisplayIntegrated, 1);

    for (int i = 0; i < MAX_FINGERS; i++) {
        BOOL isChanged = (i == changed);
        if (!gFingers[i].down && !isChanged) continue;
        BOOL touching = gFingers[i].down;
        uint32_t mask;
        if (!isChanged)       mask = 0;                       // stationary finger
        else if (action == 2) mask = kDigPosition;            // move: position only, or drags break up
        else                  mask = kDigRange | kDigTouch;   // down / up
        if (gFingers[i].edge) mask |= gEdgeMask;
        IOHIDEventRef f = IOHIDEventCreateDigitizerFingerEvent(kCFAllocatorDefault, ts, (uint32_t)i + 1,
            (uint32_t)i + 2, mask, gFingers[i].x, gFingers[i].y, 0, touching ? 1.0 : 0.0, 0,
            touching, touching, 0);
        IOHIDEventSetFloatValue(f, kFieldDigMajorRadius, 5.0);
        IOHIDEventSetFloatValue(f, kFieldDigMinorRadius, 5.0);
        IOHIDEventAppendEvent(parent, f, 0);
        CFRelease(f);
    }
    IOHIDEventSetSenderID(parent, gSenderID);
    IOHIDEventSystemClientDispatchEvent(gHidClient, parent);
    CFRelease(parent);
}

static void injectTouch(int action, int finger, double x, double y) {
    if (finger < 0 || finger >= MAX_FINGERS) return;
    x = fmin(1.0, fmax(0.0, x)); y = fmin(1.0, fmax(0.0, y));
    Finger *f = &gFingers[finger];
    if (action == 0) {
        f->down = YES; f->x = x; f->y = y;
        // Left, right and the whole bottom edge behave as edges, as on the real device
        // (Back, Home / app switcher, sliding along the home bar). The top is left out so
        // status-bar taps stay ordinary taps.
        f->edge = (x <= gEdgeZone || x >= 1.0 - gEdgeZone || y >= 1.0 - gEdgeZone);
    }
    else if (action == 2) { if (!f->down) return; f->x = x; f->y = y; }
    else if (action == 1) { if (!f->down) return; f->down = NO; f->x = x; f->y = y; }
    else return;
    dispatchTouches(finger, action);
}

static void sendKey(uint32_t page, uint32_t usage, BOOL down) {
    if (!gHidClient) return;
    IOHIDEventRef e = IOHIDEventCreateKeyboardEvent(kCFAllocatorDefault, mach_absolute_time(), page, usage, down, 0);
    if (page != 0x07) IOHIDEventSetSenderID(e, gSenderID); // keyboard-page keys route best with no sender
    IOHIDEventSystemClientDispatchEvent(gHidClient, e);
    CFRelease(e);
}

static void injectKey(uint32_t page, uint32_t usage, BOOL down) {
    NSNumber *k = @(((uint64_t)page << 32) | usage);
    if (down) {
        if ([gKeysDown containsObject:k]) return;
        [gKeysDown addObject:k];
        sendKey(page, usage, YES);
        if (page == 0x0C) {
            // Hardware buttons are never allowed to stay held: a held Power button raises the
            // power-off slider. Force a release shortly after, whatever the host does.
            dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 250 * NSEC_PER_MSEC), gHidQueue, ^{
                if ([gKeysDown containsObject:k]) { [gKeysDown removeObject:k]; sendKey(page, usage, NO); }
            });
        }
    } else {
        if (![gKeysDown containsObject:k]) return;
        [gKeysDown removeObject:k];
        sendKey(page, usage, NO);
    }
}

// Lift every finger and key. Runs on gHidQueue.
static void releaseAllLocked(void) {
    for (int i = 0; i < MAX_FINGERS; i++) {
        if (gFingers[i].down) { gFingers[i].down = NO; dispatchTouches(i, 1); }
    }
    for (NSNumber *k in [gKeysDown allObjects]) {
        uint64_t v = k.unsignedLongLongValue;
        sendKey((uint32_t)(v >> 32), (uint32_t)v, NO);
    }
    [gKeysDown removeAllObjects];
}

static void shutdownAndExit(int code) {
    static volatile int32_t once = 0;
    if (__sync_lock_test_and_set(&once, 1)) return;
    if (gHidQueue) {
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        dispatch_async(gHidQueue, ^{ releaseAllLocked(); dispatch_semaphore_signal(sem); });
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 500 * NSEC_PER_MSEC));
    }
    LOG("exit %d", code);
    _exit(code);
}

// ---------------------------------------------------------------------------------
// Display power: wake the screen at start.
// ---------------------------------------------------------------------------------
typedef mach_port_t io_object_t;
extern const mach_port_t kIOMasterPortDefault;
extern CFMutableDictionaryRef IOServiceMatching(const char *name);
extern io_object_t IOServiceGetMatchingService(mach_port_t master, CFDictionaryRef matching);
extern CFTypeRef IORegistryEntryCreateCFProperty(io_object_t entry, CFStringRef key, CFAllocatorRef alloc, uint32_t opts);
extern kern_return_t IOObjectRelease(io_object_t object);

// 1 = on, 0 = off, -1 = unknown.
static int displayPowerState(void) {
    io_object_t svc = IOServiceGetMatchingService(kIOMasterPortDefault, IOServiceMatching("AppleARMBacklight"));
    if (!svc) return -1;
    int state = -1;
    CFTypeRef pm = IORegistryEntryCreateCFProperty(svc, CFSTR("IOPowerManagement"), kCFAllocatorDefault, 0);
    if (pm && CFGetTypeID(pm) == CFDictionaryGetTypeID()) {
        CFNumberRef n = CFDictionaryGetValue(pm, CFSTR("CurrentPowerState"));
        int v = 0;
        if (n && CFGetTypeID(n) == CFNumberGetTypeID() && CFNumberGetValue(n, kCFNumberIntType, &v)) state = v > 0;
    }
    if (pm) CFRelease(pm);
    IOObjectRelease(svc);
    return state;
}

static void wakeIfAsleep(void) {
    if (displayPowerState() != 0) return; // on, or unknown: never press anything blindly
    LOG("display is off: waking");
    sendKey(0x0C, 0x40, YES);
    usleep(60000);
    sendKey(0x0C, 0x40, NO);
}

// ---------------------------------------------------------------------------------
// Clipboard (UIPasteboard, resolved lazily so nothing touches UIKit unless asked)
// ---------------------------------------------------------------------------------
static id generalPasteboard(void) {
    static BOOL loaded = NO;
    if (!loaded) { dlopen("/System/Library/Frameworks/UIKit.framework/UIKit", RTLD_NOW); loaded = YES; }
    Class cls = NSClassFromString(@"UIPasteboard");
    if (!cls) return nil;
    return ((id (*)(id, SEL))objc_msgSend)(cls, NSSelectorFromString(@"generalPasteboard"));
}
static void clipboardSet(NSString *text) {
    id pb = generalPasteboard();
    if (pb) ((void (*)(id, SEL, id))objc_msgSend)(pb, NSSelectorFromString(@"setString:"), text);
}
static NSString *clipboardGet(void) {
    id pb = generalPasteboard();
    if (!pb) return nil;
    return ((id (*)(id, SEL))objc_msgSend)(pb, NSSelectorFromString(@"string"));
}
static long clipboardChangeCount(void) {
    id pb = generalPasteboard();
    if (!pb) return -1;
    return ((long (*)(id, SEL))objc_msgSend)(pb, NSSelectorFromString(@"changeCount"));
}
static void sendClipboardToHost(void) {
    NSString *s = clipboardGet();
    if (!s) s = @"";
    NSData *d = [s dataUsingEncoding:NSUTF8StringEncoding];
    if (d.length > 256 * 1024) return;
    uint8_t hdr[5]; hdr[0] = 1; put32(hdr + 1, (uint32_t)d.length);
    pthread_mutex_lock(&gControlWriteLock);
    if (gControlFd >= 0) { sendAll(gControlFd, hdr, 5); sendAll(gControlFd, d.bytes, d.length); }
    pthread_mutex_unlock(&gControlWriteLock);
}

// ---------------------------------------------------------------------------------
// Control channel
// ---------------------------------------------------------------------------------
static void controlLoop(int fd) {
    for (;;) {
        uint8_t type;
        if (!recvAll(fd, &type, 1)) break;
        if (type == 1) {
            uint8_t b[6]; if (!recvAll(fd, b, 6)) break;
            int action = b[0], finger = b[1];
            double x = get16(b + 2) / 65535.0, y = get16(b + 4) / 65535.0;
            dispatch_async(gHidQueue, ^{ injectTouch(action, finger, x, y); });
        } else if (type == 2) {
            uint8_t b[5]; if (!recvAll(fd, b, 5)) break;
            uint32_t page = get16(b), usage = get16(b + 2); BOOL down = b[4] != 0;
            dispatch_async(gHidQueue, ^{ injectKey(page, usage, down); });
        } else if (type == 3) {
            uint8_t b[4]; if (!recvAll(fd, b, 4)) break;
            uint32_t len = get32(b);
            if (len > 256 * 1024) break;
            NSMutableData *d = [NSMutableData dataWithLength:len];
            if (len && !recvAll(fd, d.mutableBytes, len)) break;
            NSString *s = [[NSString alloc] initWithData:d encoding:NSUTF8StringEncoding];
            if (s && gClipboard) dispatch_async(dispatch_get_main_queue(), ^{ clipboardSet(s); });
        } else if (type == 4) {
            if (gClipboard) dispatch_async(dispatch_get_main_queue(), ^{ sendClipboardToHost(); });
        } else if (type == 5) {
            gForceKey = YES;
        } else if (type == 6) {
            dispatch_async(gHidQueue, ^{ releaseAllLocked(); });
        } else {
            LOG("unknown control message %d", type);
            break;
        }
    }
}

// ---------------------------------------------------------------------------------
// Server
// ---------------------------------------------------------------------------------
static void startStreaming(void) {
    static dispatch_source_t timer;
    static dispatch_queue_t q;
    if (timer) return;
    q = dispatch_queue_create("icast.video", DISPATCH_QUEUE_SERIAL);
    gSink = ^(uint64_t pts, uint32_t flags, NSData *payload) {
        uint8_t hdr[16];
        put64(hdr, pts); put32(hdr + 8, flags); put32(hdr + 12, (uint32_t)payload.length);
        pthread_mutex_lock(&gVideoLock);
        BOOL ok = gVideoFd < 0 || (sendAll(gVideoFd, hdr, 16) && sendAll(gVideoFd, payload.bytes, payload.length));
        pthread_mutex_unlock(&gVideoLock);
        if (!ok) { LOG("video client gone"); shutdownAndExit(0); }
    };
    timer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, q);
    uint64_t interval = NSEC_PER_SEC / (uint64_t)gFps;
    dispatch_source_set_timer(timer, DISPATCH_TIME_NOW, interval, interval / 10);
    dispatch_source_set_event_handler(timer, ^{
        if (gVideoFd < 0) return;
        if (!encodeOneFrame(NO) || gEncodeErrors > 30) {
            static int errs = 0;
            if (++errs > 30 || gEncodeErrors > 30) { LOG("too many encode errors"); shutdownAndExit(3); }
        }
    });
    dispatch_resume(timer);
}

static volatile int32_t gPending = 0; // connections that have not authenticated yet

static void *connectionThread(void *arg) {
    int fd = (int)(intptr_t)arg;
    int one = 1;
    setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &one, sizeof(one));
    setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof(one));
    // A client must present the session token within 3 seconds.
    struct timeval tv = {3, 0};
    setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
    uint8_t hello[17];
    BOOL ok = recvAll(fd, hello, 17) && timingsafe_bcmp(hello + 1, gToken, 16) == 0;
    __sync_fetch_and_sub(&gPending, 1);
    if (!ok) {
        LOG("rejected connection (bad or missing token)");
        close(fd); return NULL;
    }
    struct timeval none = {0, 0};
    setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &none, sizeof(none));
    gEverConnected = YES;
    if (hello[0] == 'V') {
        uint8_t hdr[12]; memcpy(hdr, "ISCP", 4); put32(hdr + 4, (uint32_t)gVideoW); put32(hdr + 8, (uint32_t)gVideoH);
        if (!sendAll(fd, hdr, 12)) { close(fd); return NULL; }
        pthread_mutex_lock(&gVideoLock);
        if (gVideoFd >= 0) close(gVideoFd);
        gVideoFd = fd; gNeedConfig = YES; gForceKey = YES;
        pthread_mutex_unlock(&gVideoLock);
        LOG("video client connected");
        dispatch_async(dispatch_get_main_queue(), ^{ startStreaming(); });
    } else if (hello[0] == 'C') {
        gControlFd = fd;
        LOG("control client connected");
        if (gClipboard) {
            // Forward clipboard changes made on the phone.
            dispatch_async(dispatch_get_main_queue(), ^{
                static dispatch_source_t t; static long last;
                last = clipboardChangeCount();
                t = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, dispatch_get_main_queue());
                dispatch_source_set_timer(t, dispatch_time(DISPATCH_TIME_NOW, NSEC_PER_SEC), NSEC_PER_SEC, NSEC_PER_SEC / 5);
                dispatch_source_set_event_handler(t, ^{
                    long c = clipboardChangeCount();
                    if (c >= 0 && c != last) { last = c; sendClipboardToHost(); }
                });
                dispatch_resume(t);
            });
        }
        controlLoop(fd);
        LOG("control client gone");
        shutdownAndExit(0); // the host owns our lifetime
    } else {
        close(fd);
    }
    return NULL;
}

static void *acceptThread(void *arg) {
    int lfd = (int)(intptr_t)arg;
    for (;;) {
        int fd = accept(lfd, NULL, NULL);
        if (fd < 0) { if (errno == EINTR) continue; break; }
        if (gPending >= 4) { close(fd); continue; } // too many unauthenticated connections
        __sync_fetch_and_add(&gPending, 1);
        pthread_t t; pthread_create(&t, NULL, connectionThread, (void *)(intptr_t)fd); pthread_detach(t);
    }
    return NULL;
}

static void *stdinWatchThread(void *arg) {
    char buf[64];
    for (;;) { ssize_t n = read(0, buf, sizeof(buf)); if (n == 0 || (n < 0 && errno != EINTR)) break; }
    LOG("stdin closed (host shell gone)");
    shutdownAndExit(0);
    return NULL;
}

static void onSignal(int sig) { shutdownAndExit(128 + sig); }

// ---------------------------------------------------------------------------------
// Probes (staged verification; none of them inject input)
// ---------------------------------------------------------------------------------
static int probeInfo(void) {
    BOOL size = detectScreenSize();
    printf("{\"render_symbol\":%s,\"screen\":\"%dx%d\",\"size_ok\":%s,\"display_on\":%d,\"uid\":%d,\"pid\":%d}\n",
           renderFn() ? "true" : "false", gNativeW, gNativeH, size ? "true" : "false", displayPowerState(), getuid(), getpid());
    return 0;
}

static int probeFrame(BOOL jpegToStdout) {
    if (!captureInit()) return 2;
    uint64_t t0 = nowUs();
    captureFrame();
    uint64_t t1 = nowUs();
    IOSurfaceLock(gSurface, kIOSurfaceLockReadOnly, NULL);
    const uint8_t *base = IOSurfaceGetBaseAddress(gSurface);
    size_t bpr = IOSurfaceGetBytesPerRow(gSurface);
    uint64_t sum = 0, nonzero = 0, samples = 0;
    for (int y = 0; y < gNativeH; y += 16) for (int x = 0; x < gNativeW; x += 16) {
        const uint8_t *p = base + (size_t)y * bpr + (size_t)x * 4;
        uint32_t v = p[0] + p[1] + p[2]; sum += v; if (v) nonzero++; samples++;
    }
    int rc = 0;
    if (jpegToStdout) {
        CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
        CGDataProviderRef prov = CGDataProviderCreateWithData(NULL, base, bpr * (size_t)gNativeH, NULL);
        CGImageRef img = CGImageCreate(gNativeW, gNativeH, 8, 32, bpr, cs,
                                       kCGImageAlphaNoneSkipFirst | kCGBitmapByteOrder32Little, prov, NULL, false,
                                       kCGRenderingIntentDefault);
        NSMutableData *out = [NSMutableData data];
        CGImageDestinationRef dst = CGImageDestinationCreateWithData((__bridge CFMutableDataRef)out, CFSTR("public.jpeg"), 1, NULL);
        if (img && dst) {
            CGImageDestinationAddImage(dst, img, (__bridge CFDictionaryRef)@{(id)kCGImageDestinationLossyCompressionQuality: @0.8});
            if (CGImageDestinationFinalize(dst)) fwrite(out.bytes, 1, out.length, stdout); else rc = 4;
        } else rc = 4;
        if (dst) CFRelease(dst);
        if (img) CGImageRelease(img);
        CGDataProviderRelease(prov); CGColorSpaceRelease(cs);
    }
    IOSurfaceUnlock(gSurface, kIOSurfaceLockReadOnly, NULL);
    LOG("frame %dx%d render=%.1fms nonzero=%.1f%% avg=%.1f", gNativeW, gNativeH, (t1 - t0) / 1000.0,
        100.0 * nonzero / samples, (double)sum / samples / 3.0);
    if (!jpegToStdout) printf("{\"w\":%d,\"h\":%d,\"render_ms\":%.2f,\"nonzero_pct\":%.1f}\n", gNativeW, gNativeH,
                              (t1 - t0) / 1000.0, 100.0 * nonzero / samples);
    return rc;
}

static int probeEncode(int frames, BOOL h264ToStdout) {
    if (!captureInit()) return 2;
    computeVideoSize();
    if (!encoderInit()) return 3;
    __block uint64_t bytes = 0; __block int packets = 0, keys = 0, configs = 0;
    gSink = ^(uint64_t pts, uint32_t flags, NSData *payload) {
        bytes += payload.length; packets++;
        if (flags & 2) keys++;
        if (flags & 1) configs++;
        if (h264ToStdout) fwrite(payload.bytes, 1, payload.length, stdout);
    };
    uint64_t t0 = nowUs(), worst = 0;
    int ok = 0;
    for (int i = 0; i < frames; i++) {
        uint64_t a = nowUs();
        if (encodeOneFrame(YES)) ok++;
        uint64_t d = nowUs() - a; if (d > worst) worst = d;
        usleep(1000000 / gFps);
    }
    double total = (nowUs() - t0) / 1000.0;
    LOG("encode %dx%d: %d/%d ok, packets=%d keys=%d configs=%d bytes=%llu worst=%.1fms total=%.0fms capture=%.1fms encode=%.1fms (avg)",
        gVideoW, gVideoH, ok, frames, packets, keys, configs, bytes, worst / 1000.0, total,
        gCapUs / 1000.0 / frames, gEncUs / 1000.0 / frames);
    if (!h264ToStdout) printf("{\"w\":%d,\"h\":%d,\"ok\":%d,\"frames\":%d,\"packets\":%d,\"keys\":%d,\"bytes\":%llu,\"worst_ms\":%.1f}\n",
                              gVideoW, gVideoH, ok, frames, packets, keys, bytes, worst / 1000.0);
    return ok > 0 && packets > 0 ? 0 : 5;
}

static int probeKey(uint32_t page, uint32_t usage) {
    if (!hidInit()) return 6;
    sendKey(page, usage, YES);
    usleep(60000);
    sendKey(page, usage, NO);
    usleep(300000);
    printf("{\"key\":\"%u/%u\",\"sender\":\"0x%llx\"}\n", page, usage, gSenderID);
    return 0;
}

// ---------------------------------------------------------------------------------
int main(int argc, char **argv) {
    @autoreleasepool {
        mach_timebase_info(&gTimebase);
        NSString *probe = nil; int probeN = 60; BOOL cleanup = NO; BOOL toStdout = NO; BOOL tokenFromStdin = NO;
        uint32_t kPage = 0x0C, kUsage = 0x40;
        for (int i = 1; i < argc; i++) {
            NSString *a = @(argv[i]);
            NSString *v = (i + 1 < argc) ? @(argv[i + 1]) : nil;
            if ([a isEqualToString:@"--port"] && v) { gPort = v.intValue; i++; }
            else if ([a isEqualToString:@"--max-size"] && v) { gMaxSize = v.intValue; i++; }
            else if ([a isEqualToString:@"--fps"] && v) { gFps = MAX(1, MIN(120, v.intValue)); i++; }
            else if ([a isEqualToString:@"--bitrate"] && v) { gBitrate = MAX(100000, v.intValue); i++; }
            else if ([a isEqualToString:@"--size"] && v) { sscanf(v.UTF8String, "%dx%d", &gNativeW, &gNativeH); i++; }
            else if ([a isEqualToString:@"--sender"] && v) { gSenderOverride = strtoull(v.UTF8String, NULL, 0); i++; }
            else if ([a isEqualToString:@"--token-stdin"]) tokenFromStdin = YES;
            else if ([a isEqualToString:@"--probe"] && v) { probe = v; i++; }
            else if ([a isEqualToString:@"--frames"] && v) { probeN = v.intValue; i++; }
            else if ([a isEqualToString:@"--page"] && v) { kPage = (uint32_t)strtoul(v.UTF8String, NULL, 0); i++; }
            else if ([a isEqualToString:@"--usage"] && v) { kUsage = (uint32_t)strtoul(v.UTF8String, NULL, 0); i++; }
            else if ([a isEqualToString:@"--stdout"]) toStdout = YES;
            else if ([a isEqualToString:@"--edge-mask"] && v) { gEdgeMask = (uint32_t)strtoul(v.UTF8String, NULL, 0); i++; }
            else if ([a isEqualToString:@"--clipboard"]) gClipboard = YES;
            else if ([a isEqualToString:@"--no-wake"]) gWake = NO;
            else if ([a isEqualToString:@"--no-stdin-watch"]) gStdinWatch = NO;
            else if ([a isEqualToString:@"--cleanup"]) cleanup = YES;
            else { LOG("unknown argument %s", argv[i]); return 64; }
        }
        if (cleanup) unlink(argv[0]); // leave nothing behind on the device

        if ([probe isEqualToString:@"info"]) return probeInfo();
        if ([probe isEqualToString:@"frame"]) return probeFrame(toStdout);
        if ([probe isEqualToString:@"encode"]) return probeEncode(probeN, toStdout);
        if ([probe isEqualToString:@"key"]) return probeKey(kPage, kUsage);
        if (probe) { LOG("unknown probe"); return 64; }

        // The session token comes in on stdin (first line, 32 hex chars) rather than as an
        // argument, so it never shows up in the process list on the device.
        if (tokenFromStdin) {
            char line[64] = {0}; size_t n = 0;
            while (n < sizeof(line) - 1) {
                char c; ssize_t r = read(0, &c, 1);
                if (r <= 0 || c == '\n') break;
                line[n++] = c;
            }
            if (n != 32) { LOG("expected a 32-character token on stdin"); return 64; }
            for (int k = 0; k < 16; k++) { unsigned b = 0; sscanf(line + 2 * k, "%2x", &b); gToken[k] = (uint8_t)b; }
        } else {
            LOG("no session token given (--token-stdin)"); return 64;
        }

        signal(SIGPIPE, SIG_IGN);
        signal(SIGHUP, onSignal); signal(SIGTERM, onSignal); signal(SIGINT, onSignal);

        if (!captureInit()) return 2;
        computeVideoSize();
        if (!encoderInit()) return 3;
        if (!hidInit()) LOG("HID unavailable: video only");
        else if (gWake) wakeIfAsleep();

        int lfd = socket(AF_INET, SOCK_STREAM, 0);
        int one = 1; setsockopt(lfd, SOL_SOCKET, SO_REUSEADDR, &one, sizeof(one));
        struct sockaddr_in addr = {0};
        addr.sin_family = AF_INET; addr.sin_port = htons((uint16_t)gPort); addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        if (bind(lfd, (struct sockaddr *)&addr, sizeof(addr)) != 0 || listen(lfd, 4) != 0) {
            LOG("cannot listen on 127.0.0.1:%d: %s", gPort, strerror(errno)); return 4;
        }
        pthread_t t; pthread_create(&t, NULL, acceptThread, (void *)(intptr_t)lfd); pthread_detach(t);
        if (gStdinWatch) { pthread_t s; pthread_create(&s, NULL, stdinWatchThread, NULL); pthread_detach(s); }

        // Nobody connected within 20 s: the host died before reaching us.
        dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 20 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{
            if (!gEverConnected) { LOG("no client connected, giving up"); shutdownAndExit(0); }
        });

        printf("READY %dx%d native=%dx%d port=%d\n", gVideoW, gVideoH, gNativeW, gNativeH, gPort);
        fflush(stdout);
        CFRunLoopRun();
    }
    return 0;
}
